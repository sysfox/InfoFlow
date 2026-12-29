use flate2::read::GzDecoder;
use futures_util::StreamExt;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs::{self, File};
use std::io::{self, Read, Write};
use std::path::{Component, Path, PathBuf};
use std::time::Duration;
use tokio::sync::mpsc;
use zip::write::SimpleFileOptions;
use zip::{ZipArchive, ZipWriter};

pub const DEFAULT_MAX_EXTRACT_BYTES: u64 = 10 * 1024 * 1024 * 1024; // 10 GiB
const IO_CHUNK: usize = 32 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ArtifactEntry {
    pub name: String,
    pub path: String,
    pub size_bytes: i64,
    pub is_dir: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mod_time: Option<String>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub mime_type: String,
}

/// Validates a relative POSIX archive/output path, rejecting empty segments escaping root,
/// `..`, leading slashes, Windows drive prefixes, NUL bytes, and backslashes starting with root.
pub fn validate_safe_rel_path(raw: &str, allow_empty: bool) -> Result<PathBuf, String> {
    if raw.contains('\0') {
        return Err("invalid path: contains NUL byte".into());
    }
    let normalized = raw.replace('\\', "/");
    let trimmed = normalized.trim();
    if trimmed.is_empty() || trimmed == "." {
        return if allow_empty {
            Ok(PathBuf::new())
        } else {
            Err("invalid path: empty path".into())
        };
    }
    if trimmed.starts_with('/') {
        return Err(format!("invalid path (absolute): {}", raw));
    }
    let bytes = trimmed.as_bytes();
    if bytes.len() >= 2 && bytes[0].is_ascii_alphabetic() && bytes[1] == b':' {
        return Err(format!("invalid path (drive prefix): {}", raw));
    }
    let mut out = PathBuf::new();
    for seg in trimmed.split('/') {
        if seg.is_empty() || seg == "." {
            continue;
        }
        if seg == ".." {
            return Err(format!("invalid path (traversal): {}", raw));
        }
        if seg.chars().any(|c| c.is_control()) {
            return Err(format!("invalid path (control character): {}", raw));
        }
        out.push(seg);
    }
    if out.as_os_str().is_empty() && !allow_empty {
        return Err("invalid path: empty after normalization".into());
    }
    Ok(out)
}

pub fn ensure_within_canonical_root(root_canon: &Path, candidate: &Path) -> Result<PathBuf, String> {
    let cand_canon = fs::canonicalize(candidate)
        .map_err(|e| format!("path not found or inaccessible: {}", e))?;
    if !cand_canon.starts_with(root_canon) {
        return Err("invalid path: escapes allowed directory root".into());
    }
    Ok(cand_canon)
}

pub fn check_no_symlink_components(base: &Path, rel: &Path) -> Result<(), String> {
    let mut cur = base.to_path_buf();
    for comp in rel.components() {
        match comp {
            Component::Normal(name) => {
                cur.push(name);
                if let Ok(meta) = fs::symlink_metadata(&cur) {
                    if meta.file_type().is_symlink() {
                        return Err(format!(
                            "invalid path: symlink component disallowed ({})",
                            cur.display()
                        ));
                    }
                }
            }
            Component::CurDir => {}
            _ => return Err("invalid path component".into()),
        }
    }
    Ok(())
}

/// Removes all entries inside `dir` (without following symlinks) and ensures `dir` exists as an empty directory.
pub fn clear_dir_contents(dir: &Path) -> Result<(), String> {
    if !dir.exists() {
        fs::create_dir_all(dir)
            .map_err(|e| format!("failed to recreate dir {}: {}", dir.display(), e))?;
        return Ok(());
    }
    let dir_meta = fs::symlink_metadata(dir)
        .map_err(|e| format!("failed to stat dir {}: {}", dir.display(), e))?;
    if dir_meta.file_type().is_symlink() {
        return Err(format!(
            "refusing to clear symlink directory {}",
            dir.display()
        ));
    }
    let entries = fs::read_dir(dir)
        .map_err(|e| format!("failed to read dir {}: {}", dir.display(), e))?;
    let mut first_err: Option<String> = None;
    for entry in entries.flatten() {
        let path = entry.path();
        let meta = match fs::symlink_metadata(&path) {
            Ok(m) => m,
            Err(e) => {
                if first_err.is_none() {
                    first_err = Some(format!("failed to stat {}: {}", path.display(), e));
                }
                continue;
            }
        };
        let res = if meta.file_type().is_symlink() {
            fs::remove_file(&path).or_else(|_| fs::remove_dir(&path))
        } else if meta.is_dir() {
            fs::remove_dir_all(&path)
        } else {
            fs::remove_file(&path)
        };
        if let Err(e) = res {
            if first_err.is_none() {
                first_err = Some(format!("failed to remove {}: {}", path.display(), e));
            }
        }
    }
    match first_err {
        Some(err) => Err(err),
        None => Ok(()),
    }
}

/// Safely extracts a `.zip`, `.tar.gz`, `.tgz`, or `.tar` archive into `dest_dir`,
/// enforcing strict Zip-Slip protection, symlink/hardlink rejection, and `max_bytes` quota.
pub fn safe_extract_archive(
    archive_path: &Path,
    dest_dir: &Path,
    max_bytes: u64,
) -> Result<(), String> {
    fs::create_dir_all(dest_dir)
        .map_err(|e| format!("failed to create extract dir {}: {}", dest_dir.display(), e))?;
    let dest_canon = fs::canonicalize(dest_dir)
        .map_err(|e| format!("failed to canonicalize extract dir: {}", e))?;

    let lower = archive_path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("")
        .to_ascii_lowercase();

    if lower.ends_with(".zip") {
        extract_zip(archive_path, &dest_canon, max_bytes)
    } else if lower.ends_with(".tar.gz") || lower.ends_with(".tgz") {
        let f = File::open(archive_path)
            .map_err(|e| format!("failed to open archive {}: {}", archive_path.display(), e))?;
        let gz = GzDecoder::new(f);
        extract_tar_reader(gz, &dest_canon, max_bytes)
    } else if lower.ends_with(".tar") {
        let f = File::open(archive_path)
            .map_err(|e| format!("failed to open archive {}: {}", archive_path.display(), e))?;
        extract_tar_reader(f, &dest_canon, max_bytes)
    } else {
        Err(format!("unsupported archive format: {}", lower))
    }
}

fn extract_zip(archive_path: &Path, dest_canon: &Path, max_bytes: u64) -> Result<(), String> {
    let file = File::open(archive_path)
        .map_err(|e| format!("failed to open zip {}: {}", archive_path.display(), e))?;
    let mut archive =
        ZipArchive::new(file).map_err(|e| format!("invalid zip archive: {}", e))?;

    let mut total_written: u64 = 0;
    let mut buf = [0u8; IO_CHUNK];

    for i in 0..archive.len() {
        let mut entry = archive
            .by_index(i)
            .map_err(|e| format!("failed to read zip entry {}: {}", i, e))?;

        let raw_name = entry.name().to_string();
        // Reject Unix symlinks (S_IFLNK = 0o120000) and special files.
        if let Some(mode) = entry.unix_mode() {
            let ftype = mode & 0o170000;
            if ftype == 0o120000 {
                return Err(format!("archive contains disallowed symlink: {}", raw_name));
            }
            if ftype != 0 && ftype != 0o100000 && ftype != 0o040000 {
                return Err(format!(
                    "archive contains disallowed special file: {}",
                    raw_name
                ));
            }
        }
        if entry.is_symlink() {
            return Err(format!("archive contains disallowed symlink: {}", raw_name));
        }

        let is_dir = entry.is_dir() || raw_name.ends_with('/');
        let rel = validate_safe_rel_path(&raw_name, is_dir)?;
        if rel.as_os_str().is_empty() {
            continue;
        }
        check_no_symlink_components(dest_canon, &rel)?;

        let out_path = dest_canon.join(&rel);
        if is_dir {
            fs::create_dir_all(&out_path)
                .map_err(|e| format!("failed to create dir {}: {}", out_path.display(), e))?;
            ensure_within_canonical_root(dest_canon, &out_path)?;
            continue;
        }

        if let Some(parent) = out_path.parent() {
            fs::create_dir_all(parent)
                .map_err(|e| format!("failed to create parent dir: {}", e))?;
            ensure_within_canonical_root(dest_canon, parent)?;
        }

        let mut out = File::create(&out_path)
            .map_err(|e| format!("failed to create file {}: {}", out_path.display(), e))?;
        loop {
            let n = entry
                .read(&mut buf)
                .map_err(|e| format!("failed to read zip entry data: {}", e))?;
            if n == 0 {
                break;
            }
            total_written = total_written.saturating_add(n as u64);
            if total_written > max_bytes {
                drop(out);
                let _ = fs::remove_file(&out_path);
                return Err(format!(
                    "archive extraction exceeded quota of {} bytes (possible zip bomb)",
                    max_bytes
                ));
            }
            out.write_all(&buf[..n])
                .map_err(|e| format!("failed to write extracted file: {}", e))?;
        }
        drop(out);
        ensure_within_canonical_root(dest_canon, &out_path)?;
    }

    Ok(())
}

/// Pure-Rust strict POSIX ustar/GNU-longname/PAX tar extractor.
/// Rejects symlinks, hardlinks, FIFOs, device nodes, absolute paths, `..`, and quota overflows.
fn extract_tar_reader<R: Read>(
    mut reader: R,
    dest_canon: &Path,
    max_bytes: u64,
) -> Result<(), String> {
    let mut header = [0u8; 512];
    let mut total_written: u64 = 0;
    let mut pending_long_name: Option<String> = None;
    let mut buf = [0u8; IO_CHUNK];

    loop {
        if !read_exact_or_eof(&mut reader, &mut header)? {
            break;
        }
        if header.iter().all(|&b| b == 0) {
            break;
        }

        let raw_name = match pending_long_name.take() {
            Some(n) => n,
            None => parse_tar_path(&header),
        };
        let size = parse_tar_octal(&header[124..136])?;
        let typeflag = header[156];
        let padded = ((size + 511) / 512) * 512;

        match typeflag {
            b'L' => {
                // GNU long name entry
                if size > 64 * 1024 {
                    return Err("tar long filename exceeds limit".into());
                }
                let mut data = vec![0u8; size as usize];
                reader
                    .read_exact(&mut data)
                    .map_err(|e| format!("truncated tar longname: {}", e))?;
                skip_bytes(&mut reader, padded - size)?;
                let trimmed = data.split(|&b| b == 0).next().unwrap_or(&data);
                pending_long_name = Some(String::from_utf8_lossy(trimmed).into_owned());
                continue;
            }
            b'x' => {
                // PAX extended header: extract `path=...` if present
                if size > 256 * 1024 {
                    return Err("tar PAX header exceeds limit".into());
                }
                let mut data = vec![0u8; size as usize];
                reader
                    .read_exact(&mut data)
                    .map_err(|e| format!("truncated tar PAX header: {}", e))?;
                skip_bytes(&mut reader, padded - size)?;
                if let Some(pax_path) = parse_pax_path(&data) {
                    pending_long_name = Some(pax_path);
                }
                continue;
            }
            b'g' => {
                // Global PAX header: ignore payload
                skip_bytes(&mut reader, padded)?;
                continue;
            }
            b'1' => {
                return Err(format!("archive contains disallowed hardlink: {}", raw_name));
            }
            b'2' => {
                return Err(format!("archive contains disallowed symlink: {}", raw_name));
            }
            b'3' | b'4' | b'6' => {
                return Err(format!(
                    "archive contains disallowed special entry: {}",
                    raw_name
                ));
            }
            b'5' => {
                let rel = validate_safe_rel_path(&raw_name, true)?;
                if !rel.as_os_str().is_empty() {
                    check_no_symlink_components(dest_canon, &rel)?;
                    let out_path = dest_canon.join(&rel);
                    fs::create_dir_all(&out_path)
                        .map_err(|e| format!("failed to create dir: {}", e))?;
                    ensure_within_canonical_root(dest_canon, &out_path)?;
                }
                skip_bytes(&mut reader, padded)?;
            }
            0 | b'0' | b'7' => {
                if total_written.saturating_add(size) > max_bytes {
                    return Err(format!(
                        "archive extraction exceeded quota of {} bytes",
                        max_bytes
                    ));
                }
                let rel = validate_safe_rel_path(&raw_name, false)?;
                check_no_symlink_components(dest_canon, &rel)?;
                let out_path = dest_canon.join(&rel);
                if let Some(parent) = out_path.parent() {
                    fs::create_dir_all(parent)
                        .map_err(|e| format!("failed to create parent dir: {}", e))?;
                    ensure_within_canonical_root(dest_canon, parent)?;
                }
                let mut out = File::create(&out_path)
                    .map_err(|e| format!("failed to create file {}: {}", out_path.display(), e))?;
                let mut remaining = size;
                while remaining > 0 {
                    let to_read = (remaining as usize).min(buf.len());
                    reader
                        .read_exact(&mut buf[..to_read])
                        .map_err(|e| format!("truncated tar entry {}: {}", raw_name, e))?;
                    total_written = total_written.saturating_add(to_read as u64);
                    if total_written > max_bytes {
                        drop(out);
                        let _ = fs::remove_file(&out_path);
                        return Err(format!(
                            "archive extraction exceeded quota of {} bytes",
                            max_bytes
                        ));
                    }
                    out.write_all(&buf[..to_read])
                        .map_err(|e| format!("failed to write tar entry: {}", e))?;
                    remaining -= to_read as u64;
                }
                skip_bytes(&mut reader, padded - size)?;
                drop(out);
                ensure_within_canonical_root(dest_canon, &out_path)?;
            }
            other => {
                return Err(format!(
                    "archive contains unsupported tar entry type '{}' ({})",
                    other as char, raw_name
                ));
            }
        }
    }
    Ok(())
}

fn read_exact_or_eof<R: Read>(reader: &mut R, buf: &mut [u8]) -> Result<bool, String> {
    let mut filled = 0;
    while filled < buf.len() {
        let n = reader
            .read(&mut buf[filled..])
            .map_err(|e| format!("archive read error: {}", e))?;
        if n == 0 {
            if filled == 0 {
                return Ok(false);
            }
            return Err("unexpected EOF inside tar header".into());
        }
        filled += n;
    }
    Ok(true)
}

fn skip_bytes<R: Read>(reader: &mut R, mut count: u64) -> Result<(), String> {
    let mut sink = [0u8; 4096];
    while count > 0 {
        let to_read = (count as usize).min(sink.len());
        let n = reader
            .read(&mut sink[..to_read])
            .map_err(|e| format!("tar skip error: {}", e))?;
        if n == 0 {
            return Err("unexpected EOF skipping tar padding".into());
        }
        count -= n as u64;
    }
    Ok(())
}

fn parse_tar_str(slice: &[u8]) -> String {
    let end = slice.iter().position(|&b| b == 0).unwrap_or(slice.len());
    String::from_utf8_lossy(&slice[..end]).into_owned()
}

fn parse_tar_path(header: &[u8; 512]) -> String {
    let name = parse_tar_str(&header[0..100]);
    let prefix = parse_tar_str(&header[345..500]);
    if !prefix.is_empty() {
        format!("{}/{}", prefix.trim_end_matches('/'), name)
    } else {
        name
    }
}

fn parse_tar_octal(slice: &[u8]) -> Result<u64, String> {
    let s = parse_tar_str(slice);
    let trimmed = s.trim();
    if trimmed.is_empty() {
        return Ok(0);
    }
    u64::from_str_radix(trimmed, 8)
        .map_err(|e| format!("invalid tar octal size '{}': {}", trimmed, e))
}

fn parse_pax_path(data: &[u8]) -> Option<String> {
    let text = String::from_utf8_lossy(data);
    for line in text.lines() {
        if let Some((_, rest)) = line.split_once(' ') {
            if let Some(val) = rest.strip_prefix("path=") {
                return Some(val.to_string());
            }
        }
    }
    None
}

/// Streams a bundle from `url` (sending `X-Node-ID` and optional `Authorization`) to a `.part`
/// temp file, verifies SHA-256 and `max_bytes`, and removes `.part` on any failure or abort.
/// Returns `(sha256_hex, size_bytes)`.
pub async fn download_bundle_streaming(
    url: &str,
    node_id: &str,
    node_token: Option<&str>,
    expected_sha256: &str,
    dest_file: &Path,
    max_bytes: u64,
) -> Result<(String, u64), String> {
    if let Some(parent) = dest_file.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create bundle cache dir: {}", e))?;
    }
    let part_path = PathBuf::from(format!(
        "{}.{}.part",
        dest_file.display(),
        uuid::Uuid::new_v4()
    ));

    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(3600))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| format!("failed to build HTTP client: {}", e))?;

    let mut req = client.get(url).header("X-Node-ID", node_id);
    if let Some(tok) = node_token {
        if !tok.is_empty() {
            req = req.header("Authorization", format!("Bearer {}", tok));
        }
    }

    let resp = req
        .send()
        .await
        .map_err(|e| format!("bundle download request failed: {}", e))?;
    if !resp.status().is_success() {
        return Err(format!("bundle download returned HTTP {}", resp.status()));
    }
    if let Some(cl) = resp.content_length() {
        if max_bytes > 0 && cl > max_bytes {
            return Err(format!(
                "bundle Content-Length ({}) exceeds limit ({})",
                cl, max_bytes
            ));
        }
    }

    let mut out = File::create(&part_path)
        .map_err(|e| format!("failed to create partial download file: {}", e))?;
    let mut hasher = Sha256::new();
    let mut total: u64 = 0;
    let mut stream = resp.bytes_stream();

    let res: Result<(), String> = async {
        while let Some(chunk_res) = stream.next().await {
            let chunk = chunk_res.map_err(|e| format!("bundle download stream error: {}", e))?;
            total = total.saturating_add(chunk.len() as u64);
            if max_bytes > 0 && total > max_bytes {
                return Err(format!("bundle download exceeded limit ({} bytes)", max_bytes));
            }
            hasher.update(&chunk);
            out.write_all(&chunk)
                .map_err(|e| format!("failed to write bundle temp file: {}", e))?;
        }
        out.sync_all()
            .map_err(|e| format!("failed to fsync bundle temp file: {}", e))?;
        Ok(())
    }
    .await;

    drop(out);
    if let Err(e) = res {
        let _ = fs::remove_file(&part_path);
        return Err(e);
    }

    let actual_sha = hex::encode(hasher.finalize());
    if !expected_sha256.trim().is_empty() {
        if let Err(e) = agent_common::ota::verify_digest_hex(&actual_sha, expected_sha256) {
            let _ = fs::remove_file(&part_path);
            return Err(e);
        }
    }

    if let Err(e) = fs::rename(&part_path, dest_file) {
        let _ = fs::remove_file(&part_path);
        return Err(format!("failed to finalize downloaded bundle: {}", e));
    }

    Ok((actual_sha, total))
}

pub fn list_job_outputs(outputs_dir: &Path, rel_subpath: &str) -> Result<Vec<ArtifactEntry>, String> {
    if !outputs_dir.exists() {
        return Ok(Vec::new());
    }
    let root_canon = fs::canonicalize(outputs_dir)
        .map_err(|e| format!("outputs directory inaccessible: {}", e))?;
    let rel = validate_safe_rel_path(rel_subpath, true)?;
    if !rel.as_os_str().is_empty() {
        check_no_symlink_components(&root_canon, &rel)?;
    }
    let target = if rel.as_os_str().is_empty() {
        root_canon.clone()
    } else {
        ensure_within_canonical_root(&root_canon, &root_canon.join(&rel))?
    };
    if !target.is_dir() {
        return Err("requested path is not a directory".into());
    }

    let mut entries = Vec::new();
    let rd = fs::read_dir(&target).map_err(|e| format!("failed to read outputs dir: {}", e))?;
    for item in rd.flatten() {
        let meta = match fs::symlink_metadata(item.path()) {
            Ok(m) => m,
            Err(_) => continue,
        };
        if meta.file_type().is_symlink() {
            continue;
        }
        let name = item.file_name().to_string_lossy().into_owned();
        let rel_item = if rel.as_os_str().is_empty() {
            name.clone()
        } else {
            format!("{}/{}", rel.to_string_lossy().replace('\\', "/"), name)
        };
        let mod_time = meta.modified().ok().map(|t| {
            let dt: chrono::DateTime<chrono::Utc> = t.into();
            dt.to_rfc3339()
        });
        let is_dir = meta.is_dir();
        let size_bytes = if is_dir { 0 } else { meta.len() as i64 };
        let mime_type = if is_dir {
            String::new()
        } else {
            guess_mime(&name).to_string()
        };
        entries.push(ArtifactEntry {
            name,
            path: rel_item,
            size_bytes,
            is_dir,
            mod_time,
            mime_type,
        });
    }
    entries.sort_by(|a, b| b.is_dir.cmp(&a.is_dir).then_with(|| a.name.cmp(&b.name)));
    Ok(entries)
}

pub fn summarize_outputs_dir(outputs_dir: &Path) -> serde_json::Value {
    let mut file_count: u64 = 0;
    let mut total_bytes: u64 = 0;
    if let Ok(root_canon) = fs::canonicalize(outputs_dir) {
        walk_summary(&root_canon, &root_canon, &mut file_count, &mut total_bytes);
    }
    serde_json::json!({
        "file_count": file_count,
        "total_bytes": total_bytes,
        "scanned_at": chrono::Utc::now().to_rfc3339(),
    })
}

fn walk_summary(root_canon: &Path, dir: &Path, files: &mut u64, bytes: &mut u64) {
    let Ok(rd) = fs::read_dir(dir) else { return };
    for entry in rd.flatten() {
        let path = entry.path();
        let Ok(meta) = fs::symlink_metadata(&path) else {
            continue;
        };
        if meta.file_type().is_symlink() {
            continue;
        }
        if meta.is_dir() {
            if let Ok(canon) = fs::canonicalize(&path) {
                if canon.starts_with(root_canon) {
                    walk_summary(root_canon, &canon, files, bytes);
                }
            }
        } else if meta.is_file() {
            *files = files.saturating_add(1);
            *bytes = bytes.saturating_add(meta.len());
        }
    }
}

struct BoundedSeekWriter<W> {
    inner: W,
    pos: u64,
    high_water: u64,
    max_bytes: u64,
    exceeded: bool,
}

impl<W: Write + io::Seek> Write for BoundedSeekWriter<W> {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        let next_pos = self.pos.saturating_add(buf.len() as u64);
        let next_high = self.high_water.max(next_pos);
        if self.max_bytes > 0 && next_high > self.max_bytes {
            self.exceeded = true;
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                format!("artifact archive exceeds limit ({} bytes)", self.max_bytes),
            ));
        }
        let n = self.inner.write(buf)?;
        self.pos = self.pos.saturating_add(n as u64);
        self.high_water = self.high_water.max(self.pos);
        Ok(n)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.inner.flush()
    }
}

impl<W: io::Seek> io::Seek for BoundedSeekWriter<W> {
    fn seek(&mut self, pos: io::SeekFrom) -> io::Result<u64> {
        let new_pos = self.inner.seek(pos)?;
        self.pos = new_pos;
        Ok(new_pos)
    }
}

fn build_bounded_zip(
    root_canon: &Path,
    target: &Path,
    tmp_zip_path: &Path,
    max_bytes: u64,
) -> Result<(), String> {
    let zf = File::create(tmp_zip_path)
        .map_err(|e| format!("failed to create temp zip: {}", e))?;
    let mut bounded = BoundedSeekWriter {
        inner: zf,
        pos: 0,
        high_water: 0,
        max_bytes,
        exceeded: false,
    };
    let res = (|| -> Result<(), String> {
        let mut zip = ZipWriter::new(&mut bounded);
        let opts =
            SimpleFileOptions::default().compression_method(zip::CompressionMethod::Deflated);
        if target.is_file() {
            let name = target
                .file_name()
                .and_then(|n| n.to_str())
                .unwrap_or("artifact");
            zip.start_file(name, opts)
                .map_err(|e| format!("zip start_file failed: {}", e))?;
            let mut f = File::open(target).map_err(|e| e.to_string())?;
            io::copy(&mut f, &mut zip).map_err(|e| e.to_string())?;
        } else {
            add_dir_to_zip(root_canon, target, "", &mut zip, opts)?;
        }
        zip.finish()
            .map_err(|e| format!("zip finish failed: {}", e))?;
        Ok(())
    })();
    if bounded.exceeded {
        return Err(format!("artifact archive exceeds limit ({} bytes)", max_bytes));
    }
    res?;
    bounded.inner.sync_all().map_err(|e| e.to_string())?;
    Ok(())
}

/// Streams a single artifact file or a `.zip` archive of a directory via HTTP PUT,
/// always sending `X-Node-ID` and rejecting any path traversal or escaping symlinks.
pub async fn stream_artifact_upload(
    url: &str,
    node_id: &str,
    node_token: Option<&str>,
    outputs_dir: &Path,
    rel_path: &str,
    as_zip: bool,
    max_bytes: u64,
) -> Result<(), String> {
    let root_canon = fs::canonicalize(outputs_dir)
        .map_err(|e| format!("outputs directory not found: {}", e))?;
    let rel = validate_safe_rel_path(rel_path, as_zip)?;
    if !rel.as_os_str().is_empty() {
        check_no_symlink_components(&root_canon, &rel)?;
    }
    let target = if rel.as_os_str().is_empty() {
        root_canon.clone()
    } else {
        ensure_within_canonical_root(&root_canon, &root_canon.join(&rel))?
    };

    let (tx, rx) = mpsc::channel::<Result<Vec<u8>, io::Error>>(8);

    let producer = if as_zip || target.is_dir() {
        tokio::task::spawn_blocking(move || {
            let tmp_zip_path = std::env::temp_dir().join(format!(
                "infoflow-artifact-{}.zip",
                uuid::Uuid::new_v4()
            ));
            struct RemoveFileOnDrop(PathBuf);
            impl Drop for RemoveFileOnDrop {
                fn drop(&mut self) {
                    let _ = fs::remove_file(&self.0);
                }
            }
            let _cleanup = RemoveFileOnDrop(tmp_zip_path.clone());

            let build_res = build_bounded_zip(&root_canon, &target, &tmp_zip_path, max_bytes);
            if let Err(msg) = build_res {
                let _ = tx.blocking_send(Err(io::Error::new(io::ErrorKind::Other, msg.clone())));
                return Err(msg);
            }

            let mut f = File::open(&tmp_zip_path).map_err(|e| e.to_string())?;
            let mut buf = vec![0u8; IO_CHUNK];
            loop {
                let n = f.read(&mut buf).map_err(|e| e.to_string())?;
                if n == 0 {
                    break;
                }
                if tx.blocking_send(Ok(buf[..n].to_vec())).is_err() {
                    return Err("artifact upload stream closed early".into());
                }
            }
            Ok(())
        })
    } else {
        tokio::task::spawn_blocking(move || {
            let mut f = File::open(&target).map_err(|e| format!("open artifact failed: {}", e))?;
            let mut buf = vec![0u8; IO_CHUNK];
            let mut total: u64 = 0;
            loop {
                let n = f.read(&mut buf).map_err(|e| e.to_string())?;
                if n == 0 {
                    break;
                }
                total = total.saturating_add(n as u64);
                if max_bytes > 0 && total > max_bytes {
                    let msg = format!("artifact exceeds transfer limit ({} bytes)", max_bytes);
                    let _ = tx.blocking_send(Err(io::Error::new(io::ErrorKind::InvalidData, msg.clone())));
                    return Err(msg);
                }
                if tx.blocking_send(Ok(buf[..n].to_vec())).is_err() {
                    return Err("artifact upload stream closed early".into());
                }
            }
            Ok(())
        })
    };

    let body_stream = futures_util::stream::unfold(rx, |mut rx| async move {
        rx.recv().await.map(|item| (item, rx))
    });

    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(3600))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| format!("failed to build HTTP client: {}", e))?;

    let mut req = client
        .put(url)
        .header("X-Node-ID", node_id)
        .header(
            "Content-Type",
            if as_zip {
                "application/zip"
            } else {
                "application/octet-stream"
            },
        )
        .body(reqwest::Body::wrap_stream(body_stream));
    if let Some(tok) = node_token {
        if !tok.is_empty() {
            req = req.header("Authorization", format!("Bearer {}", tok));
        }
    }

    let resp = req
        .send()
        .await
        .map_err(|e| format!("artifact upload failed: {}", e))?;
    let prod_res = producer
        .await
        .map_err(|e| format!("artifact producer task panicked: {}", e))?;
    prod_res?;
    if !resp.status().is_success() {
        return Err(format!("artifact upload returned HTTP {}", resp.status()));
    }
    Ok(())
}

fn add_dir_to_zip<W: Write + io::Seek>(
    root_canon: &Path,
    dir: &Path,
    prefix: &str,
    zip: &mut ZipWriter<W>,
    opts: SimpleFileOptions,
) -> Result<(), String> {
    let rd = fs::read_dir(dir).map_err(|e| format!("read_dir failed: {}", e))?;
    for entry in rd.flatten() {
        let path = entry.path();
        let Ok(meta) = fs::symlink_metadata(&path) else {
            continue;
        };
        if meta.file_type().is_symlink() {
            continue;
        }
        let name = entry.file_name().to_string_lossy().into_owned();
        let rel_name = if prefix.is_empty() {
            name
        } else {
            format!("{}/{}", prefix, name)
        };
        if meta.is_dir() {
            let canon = ensure_within_canonical_root(root_canon, &path)?;
            add_dir_to_zip(root_canon, &canon, &rel_name, zip, opts)?;
        } else if meta.is_file() {
            let canon = ensure_within_canonical_root(root_canon, &path)?;
            zip.start_file(&rel_name, opts)
                .map_err(|e| format!("zip start_file failed: {}", e))?;
            let mut f = File::open(&canon).map_err(|e| e.to_string())?;
            io::copy(&mut f, zip).map_err(|e| e.to_string())?;
        }
    }
    Ok(())
}

fn guess_mime(filename: &str) -> &'static str {
    let lower = filename.to_ascii_lowercase();
    if lower.ends_with(".png") {
        "image/png"
    } else if lower.ends_with(".jpg") || lower.ends_with(".jpeg") {
        "image/jpeg"
    } else if lower.ends_with(".webp") {
        "image/webp"
    } else if lower.ends_with(".json") {
        "application/json"
    } else if lower.ends_with(".csv") {
        "text/csv"
    } else if lower.ends_with(".md") {
        "text/markdown"
    } else if lower.ends_with(".log") || lower.ends_with(".txt") || lower.ends_with(".yaml") || lower.ends_with(".yml") {
        "text/plain"
    } else if lower.ends_with(".zip") {
        "application/zip"
    } else {
        "application/octet-stream"
    }
}

/// Tail helper reading up to `tail_lines` and `max_bytes` from a job log file.
pub fn read_log_tail(log_path: &Path, tail_lines: usize, max_bytes: usize) -> (String, bool) {
    let Ok(bytes) = fs::read(log_path) else {
        return (String::new(), false);
    };
    let mut truncated = false;
    let slice = if max_bytes > 0 && bytes.len() > max_bytes {
        truncated = true;
        let mut start = bytes.len() - max_bytes;
        while start < bytes.len() && (bytes[start] & 0xC0) == 0x80 {
            start += 1;
        }
        &bytes[start..]
    } else {
        &bytes[..]
    };
    let text = String::from_utf8_lossy(slice).into_owned();
    if tail_lines > 0 {
        let lines: Vec<&str> = text.lines().collect();
        if lines.len() > tail_lines {
            let joined = lines[lines.len() - tail_lines..].join("\n");
            return (joined, true);
        }
    }
    (text, truncated)
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    fn make_temp_dir(tag: &str) -> PathBuf {
        let d = std::env::temp_dir().join(format!("infoflow-files-{}-{}", tag, uuid::Uuid::new_v4()));
        fs::create_dir_all(&d).unwrap();
        d
    }

    #[test]
    fn rejects_zip_slip_absolute_symlink_and_zip_bomb() {
        let root = make_temp_dir("evil");
        let dest = root.join("work");
        fs::create_dir_all(&dest).unwrap();

        // 1. Zip-Slip (`../evil.txt`)
        let slip_zip = root.join("slip.zip");
        {
            let f = File::create(&slip_zip).unwrap();
            let mut z = ZipWriter::new(f);
            z.start_file("../evil.txt", SimpleFileOptions::default()).unwrap();
            z.write_all(b"pwned").unwrap();
            z.finish().unwrap();
        }
        assert!(safe_extract_archive(&slip_zip, &dest, 1024 * 1024).is_err());
        assert!(!root.join("evil.txt").exists());

        // 2. Absolute path (`/etc/evil`)
        let abs_zip = root.join("abs.zip");
        {
            let f = File::create(&abs_zip).unwrap();
            let mut z = ZipWriter::new(f);
            z.start_file("/etc/evil", SimpleFileOptions::default()).unwrap();
            z.write_all(b"pwned").unwrap();
            z.finish().unwrap();
        }
        assert!(safe_extract_archive(&abs_zip, &dest, 1024 * 1024).is_err());

        // 3. Symlink entry
        let sym_zip = root.join("sym.zip");
        {
            let f = File::create(&sym_zip).unwrap();
            let mut z = ZipWriter::new(f);
            z.add_symlink("link", "/etc/passwd", SimpleFileOptions::default())
                .unwrap();
            z.finish().unwrap();
        }
        assert!(safe_extract_archive(&sym_zip, &dest, 1024 * 1024).is_err());

        // 4. Zip Bomb over quota
        let bomb_zip = root.join("bomb.zip");
        {
            let f = File::create(&bomb_zip).unwrap();
            let mut z = ZipWriter::new(f);
            z.start_file("big.bin", SimpleFileOptions::default()).unwrap();
            z.write_all(&vec![b'A'; 4096]).unwrap();
            z.finish().unwrap();
        }
        assert!(safe_extract_archive(&bomb_zip, &dest, 1024).is_err());

        // 5. Tar hardlink rejected
        let tar_path = root.join("hard.tar");
        {
            let mut hdr = [0u8; 512];
            hdr[..5].copy_from_slice(b"hlink");
            hdr[124..135].copy_from_slice(b"00000000000");
            hdr[156] = b'1';
            let mut f = File::create(&tar_path).unwrap();
            f.write_all(&hdr).unwrap();
            f.write_all(&[0u8; 1024]).unwrap();
        }
        assert!(safe_extract_archive(&tar_path, &dest, 1024 * 1024).is_err());

        // 6. Valid zip succeeds
        let ok_zip = root.join("ok.zip");
        {
            let f = File::create(&ok_zip).unwrap();
            let mut z = ZipWriter::new(f);
            z.start_file("src/main.py", SimpleFileOptions::default()).unwrap();
            z.write_all(b"print('ok')\n").unwrap();
            z.finish().unwrap();
        }
        assert!(safe_extract_archive(&ok_zip, &dest, 1024 * 1024).is_ok());
        assert!(dest.join("src").join("main.py").is_file());

        let _ = fs::remove_dir_all(&root);
    }

    #[tokio::test]
    async fn aborted_download_removes_partial_temp_file() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();

        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut req_buf = [0u8; 1024];
            let n = sock.read(&mut req_buf).await.unwrap();
            let req_text = String::from_utf8_lossy(&req_buf[..n]);
            assert!(
                req_text.to_ascii_lowercase().contains("x-node-id: node-test-1"),
                "expected X-Node-ID header in request: {}",
                req_text
            );
            // Advertise 100 bytes but send only 5 bytes and abruptly close.
            sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello")
                .await
                .unwrap();
            let _ = sock.shutdown().await;
        });

        let dir = make_temp_dir("dl");
        let dest = dir.join("bundle.zip");
        let url = format!("http://{}/api/v1/agent/compute/transfers/t1", addr);
        let res = download_bundle_streaming(&url, "node-test-1", None, "", &dest, 1024 * 1024).await;
        assert!(res.is_err());
        assert!(!dest.exists());
        let leftover: Vec<_> = fs::read_dir(&dir)
            .unwrap()
            .flatten()
            .filter(|e| e.file_name().to_string_lossy().ends_with(".part"))
            .collect();
        assert!(leftover.is_empty(), "expected no leftover .part files");
        let _ = server.await;
        let _ = fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn list_and_upload_reject_path_traversal() {
        let dir = make_temp_dir("trav");
        let outputs = dir.join("outputs");
        fs::create_dir_all(&outputs).unwrap();
        fs::write(dir.join("secret.txt"), b"top-secret").unwrap();
        fs::write(outputs.join("result.txt"), b"ok").unwrap();

        assert!(list_job_outputs(&outputs, "../").is_err());
        assert!(list_job_outputs(&outputs, "/etc").is_err());
        let ok = list_job_outputs(&outputs, "").unwrap();
        assert_eq!(ok.len(), 1);
        assert_eq!(ok[0].name, "result.txt");

        let up = stream_artifact_upload(
            "http://127.0.0.1:1/never",
            "node-1",
            None,
            &outputs,
            "../secret.txt",
            false,
            1024,
        )
        .await;
        assert!(up.is_err());

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn oversized_dir_zip_aborts_before_exceeding_max_bytes() {
        let dir = make_temp_dir("zip-cap");
        let outputs = dir.join("outputs");
        fs::create_dir_all(&outputs).unwrap();
        // Write pseudo-random/incompressible bytes so deflate cannot shrink below max_bytes.
        let mut data = vec![0u8; 32 * 1024];
        getrandom::getrandom(&mut data).unwrap();
        fs::write(outputs.join("blob.bin"), &data).unwrap();

        let root_canon = fs::canonicalize(&outputs).unwrap();
        let tmp_zip = dir.join("out.zip");
        let res = build_bounded_zip(&root_canon, &root_canon, &tmp_zip, 4096);
        assert!(res.is_err(), "expected bounded zip writer to abort when exceeding max_bytes");
        let err_msg = res.unwrap_err();
        assert!(
            err_msg.contains("exceeds limit"),
            "unexpected error message: {}",
            err_msg
        );
        if let Ok(meta) = fs::metadata(&tmp_zip) {
            assert!(meta.len() <= 4096, "temp zip should never grow past max_bytes");
        }
        let _ = fs::remove_dir_all(&dir);
    }
}
