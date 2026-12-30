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
pub const DEFAULT_MAX_ARCHIVE_FILES: usize = 1000;
pub const MAX_ALLOWED_ARCHIVE_FILES: usize = 10_000;
pub const MAX_MANIFEST_JSON_BYTES: usize = 1024 * 1024; // 1 MiB safety cap for WS frames
pub const DEFAULT_ARCHIVE_CONCURRENCY: usize = 3;
pub const DEFAULT_ARCHIVE_MAX_RETRIES: usize = 3;
pub const DEFAULT_ARCHIVE_RETRY_BASE_MS: u64 = 500;
const IO_CHUNK: usize = 32 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ArtifactManifestEntry {
    pub path: String,
    pub size_bytes: u64,
    pub mime_type: String,
    pub sha256: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OutputScanResult {
    pub file_count: u64,
    pub total_bytes: u64,
    pub manifest: Vec<ArtifactManifestEntry>,
    pub truncated: bool,
    pub scanned_at: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ArchiveArtifactFile {
    pub rel_path: String,
    pub upload_url: String,
    pub size_bytes: u64,
    #[serde(default)]
    pub content_type: String,
    #[serde(default)]
    pub content_disposition: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ArchiveFailedFile {
    pub rel_path: String,
    pub error: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ArchiveProgress {
    pub uploaded_files: usize,
    pub total_files: usize,
    pub uploaded_bytes: u64,
    pub total_bytes: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ArchiveBatchResult {
    pub ok: bool,
    pub uploaded_files: usize,
    pub error: String,
    pub failed_files: Vec<ArchiveFailedFile>,
}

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

const MAX_REQUIREMENTS_BYTES: u64 = 64 * 1024;

/// Safely reads `requirements.txt` (at most 64 KiB) from a cached `.zip`, `.tar.gz`,
/// `.tgz`, or `.tar` bundle without extracting anything to disk.
pub fn read_archive_requirements_txt(
    archive_path: &Path,
    working_subdir: &str,
) -> Result<Option<(String, String)>, String> {
    let subdir = validate_safe_rel_path(working_subdir, true)?;
    let target_rel = if subdir.as_os_str().is_empty() {
        "requirements.txt".to_string()
    } else {
        let mut parts: Vec<String> = subdir
            .components()
            .map(|c| c.as_os_str().to_string_lossy().into_owned())
            .collect();
        parts.push("requirements.txt".to_string());
        parts.join("/")
    };

    let lower = archive_path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("")
        .to_ascii_lowercase();

    if lower.ends_with(".zip") {
        let file = File::open(archive_path)
            .map_err(|e| format!("failed to open zip {}: {}", archive_path.display(), e))?;
        let mut archive =
            ZipArchive::new(file).map_err(|e| format!("invalid zip archive: {}", e))?;
        let mut single_root_match: Option<(String, String)> = None;
        for i in 0..archive.len() {
            let mut entry = archive
                .by_index(i)
                .map_err(|e| format!("failed to read zip entry {}: {}", i, e))?;
            if entry.is_dir() {
                continue;
            }
            if let Some(mode) = entry.unix_mode() {
                let ftype = mode & 0o170000;
                if ftype == 0o120000 {
                    continue;
                }
            }
            let norm = normalize_archive_entry_name(entry.name());
            if norm.eq_ignore_ascii_case(&target_rel) {
                let text = read_bounded_utf8(&mut entry, MAX_REQUIREMENTS_BYTES)?;
                return Ok(Some((norm, text)));
            }
            if subdir.as_os_str().is_empty()
                && single_root_match.is_none()
                && is_single_top_dir_requirements(&norm)
            {
                let text = read_bounded_utf8(&mut entry, MAX_REQUIREMENTS_BYTES)?;
                single_root_match = Some((norm, text));
            }
        }
        return Ok(single_root_match);
    }

    if lower.ends_with(".tar.gz") || lower.ends_with(".tgz") {
        let f = File::open(archive_path)
            .map_err(|e| format!("failed to open archive {}: {}", archive_path.display(), e))?;
        return read_tar_requirements_txt(GzDecoder::new(f), &target_rel, subdir.as_os_str().is_empty());
    }
    if lower.ends_with(".tar") {
        let f = File::open(archive_path)
            .map_err(|e| format!("failed to open archive {}: {}", archive_path.display(), e))?;
        return read_tar_requirements_txt(f, &target_rel, subdir.as_os_str().is_empty());
    }
    Ok(None)
}

fn normalize_archive_entry_name(raw: &str) -> String {
    let s = raw.replace('\\', "/");
    let mut parts = Vec::new();
    for seg in s.split('/') {
        if seg.is_empty() || seg == "." {
            continue;
        }
        if seg == ".." {
            return String::new();
        }
        parts.push(seg);
    }
    parts.join("/")
}

fn is_single_top_dir_requirements(norm: &str) -> bool {
    let mut it = norm.split('/');
    let Some(_top) = it.next() else { return false };
    let Some(file) = it.next() else { return false };
    it.next().is_none() && file.eq_ignore_ascii_case("requirements.txt")
}

fn read_bounded_utf8<R: Read>(reader: &mut R, max_bytes: u64) -> Result<String, String> {
    let mut buf = Vec::new();
    reader
        .take(max_bytes + 1)
        .read_to_end(&mut buf)
        .map_err(|e| format!("failed to read requirements.txt: {}", e))?;
    if buf.len() as u64 > max_bytes {
        buf.truncate(max_bytes as usize);
    }
    Ok(String::from_utf8_lossy(&buf).into_owned())
}

fn read_tar_requirements_txt<R: Read>(
    mut reader: R,
    target_rel: &str,
    allow_single_top: bool,
) -> Result<Option<(String, String)>, String> {
    let mut header = [0u8; 512];
    let mut pending_long_name: Option<String> = None;
    let mut single_root_match: Option<(String, String)> = None;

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
            0 | b'0' | b'7' => {
                let norm = normalize_archive_entry_name(&raw_name);
                let exact = norm.eq_ignore_ascii_case(target_rel);
                let nested = allow_single_top
                    && single_root_match.is_none()
                    && is_single_top_dir_requirements(&norm);
                if exact || nested {
                    let read_len = size.min(MAX_REQUIREMENTS_BYTES);
                    let mut buf = vec![0u8; read_len as usize];
                    reader
                        .read_exact(&mut buf)
                        .map_err(|e| format!("truncated tar requirements.txt: {}", e))?;
                    skip_bytes(&mut reader, padded - read_len)?;
                    let text = String::from_utf8_lossy(&buf).into_owned();
                    if exact {
                        return Ok(Some((norm, text)));
                    }
                    single_root_match = Some((norm, text));
                } else {
                    skip_bytes(&mut reader, padded)?;
                }
            }
            _ => {
                skip_bytes(&mut reader, padded)?;
            }
        }
    }
    Ok(single_root_match)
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

fn sanitize_reqwest_error(label: &str, err: &reqwest::Error) -> String {
    if err.is_redirect() {
        format!("{}: HTTP redirect rejected", label)
    } else if err.is_timeout() {
        format!("{}: request timed out", label)
    } else if err.is_connect() {
        format!("{}: connection failed", label)
    } else if let Some(status) = err.status() {
        format!("{}: HTTP {}", label, status.as_u16())
    } else if err.is_body() {
        format!("{}: stream body error", label)
    } else if err.is_request() {
        format!("{}: request error", label)
    } else {
        format!("{}: transport error", label)
    }
}

fn open_regular_file_nofollow(path: &Path) -> Result<(File, u64), String> {
    let sym_meta =
        fs::symlink_metadata(path).map_err(|_| "file not found or inaccessible".to_string())?;
    if sym_meta.file_type().is_symlink() {
        return Err("symlink files are disallowed".to_string());
    }
    if !sym_meta.file_type().is_file() {
        return Err("only regular files are allowed".to_string());
    }
    let mut opts = fs::OpenOptions::new();
    opts.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.custom_flags(libc::O_NOFOLLOW);
    }
    let file = opts
        .open(path)
        .map_err(|e| format!("failed to open file: {}", e.kind()))?;
    let meta = file
        .metadata()
        .map_err(|e| format!("failed to stat opened file: {}", e.kind()))?;
    if !meta.file_type().is_file() {
        return Err("only regular files are allowed".to_string());
    }
    Ok((file, meta.len()))
}

pub fn sha256_regular_file(path: &Path) -> Result<(String, u64), String> {
    let (mut file, _declared_len) = open_regular_file_nofollow(path)?;
    let mut hasher = Sha256::new();
    let mut buf = [0u8; IO_CHUNK];
    let mut total: u64 = 0;
    loop {
        let n = file
            .read(&mut buf)
            .map_err(|e| format!("failed to read file: {}", e.kind()))?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
        total = total.saturating_add(n as u64);
    }
    Ok((hex::encode(hasher.finalize()), total))
}

pub fn verify_cached_bundle_sha256(path: &Path, expected_sha256: &str) -> Result<bool, String> {
    let expected = expected_sha256.trim().to_ascii_lowercase();
    if expected.len() != 64 || !expected.chars().all(|c| c.is_ascii_hexdigit()) {
        return Err("invalid expected bundle_sha256".to_string());
    }
    let Ok(sym_meta) = fs::symlink_metadata(path) else {
        return Ok(false);
    };
    if sym_meta.file_type().is_symlink() || !sym_meta.file_type().is_file() {
        return Ok(false);
    }
    let (actual_sha, _) = sha256_regular_file(path)?;
    Ok(agent_common::ota::verify_digest_hex(&actual_sha, &expected).is_ok())
}

/// Streams a bundle from a presigned S3/COS URL to a `.part` temp file in the same
/// directory as `dest_file`, with HTTP redirects disabled, NO InfoFlow auth headers,
/// max byte cap, SHA-256 verification, and atomic rename on success.
/// Never includes the URL or query parameters in error messages or logs.
pub async fn download_presigned_bundle_streaming(
    url: &str,
    expected_sha256: &str,
    dest_file: &Path,
    max_bytes: u64,
) -> Result<(String, u64), String> {
    agent_common::ota::validate_presigned_url(url)?;
    let expected = expected_sha256.trim().to_ascii_lowercase();
    if expected.len() != 64 || !expected.chars().all(|c| c.is_ascii_hexdigit()) {
        return Err("bundle_sha256 must be a valid 64-character hex digest".to_string());
    }
    if let Some(parent) = dest_file.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create bundle cache dir: {}", e.kind()))?;
        let pmeta = fs::symlink_metadata(parent)
            .map_err(|e| format!("failed to stat bundle cache dir: {}", e.kind()))?;
        if pmeta.file_type().is_symlink() {
            return Err("bundle cache directory must not be a symlink".to_string());
        }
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
        .map_err(|_| "failed to build HTTP client".to_string())?;

    let resp = client
        .get(url)
        .send()
        .await
        .map_err(|e| sanitize_reqwest_error("bundle download", &e))?;
    if resp.status().is_redirection() {
        return Err("bundle download: HTTP redirect rejected".to_string());
    }
    if !resp.status().is_success() {
        return Err(format!("bundle download: HTTP {}", resp.status().as_u16()));
    }
    if let Some(cl) = resp.content_length() {
        if max_bytes > 0 && cl > max_bytes {
            return Err(format!(
                "bundle download: Content-Length ({}) exceeds limit ({})",
                cl, max_bytes
            ));
        }
    }

    let mut opts = fs::OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600).custom_flags(libc::O_NOFOLLOW);
    }
    let mut out = opts
        .open(&part_path)
        .map_err(|e| format!("failed to create partial download file: {}", e.kind()))?;
    let mut hasher = Sha256::new();
    let mut total: u64 = 0;
    let mut stream = resp.bytes_stream();

    let res: Result<(), String> = async {
        while let Some(chunk_res) = stream.next().await {
            let chunk = chunk_res.map_err(|e| sanitize_reqwest_error("bundle download", &e))?;
            total = total.saturating_add(chunk.len() as u64);
            if max_bytes > 0 && total > max_bytes {
                return Err(format!("bundle download: exceeded limit ({} bytes)", max_bytes));
            }
            hasher.update(&chunk);
            out.write_all(&chunk)
                .map_err(|e| format!("failed to write bundle temp file: {}", e.kind()))?;
        }
        out.sync_all()
            .map_err(|e| format!("failed to fsync bundle temp file: {}", e.kind()))?;
        Ok(())
    }
    .await;

    drop(out);
    if let Err(e) = res {
        let _ = fs::remove_file(&part_path);
        return Err(e);
    }

    let actual_sha = hex::encode(hasher.finalize());
    if let Err(e) = agent_common::ota::verify_digest_hex(&actual_sha, &expected) {
        let _ = fs::remove_file(&part_path);
        return Err(e);
    }

    if let Err(e) = fs::rename(&part_path, dest_file) {
        let _ = fs::remove_file(&part_path);
        return Err(format!("failed to finalize downloaded bundle: {}", e.kind()));
    }

    Ok((actual_sha, total))
}

pub fn scan_outputs_manifest(outputs_dir: &Path, max_files: usize) -> OutputScanResult {
    let effective_max = if max_files == 0 {
        DEFAULT_MAX_ARCHIVE_FILES
    } else {
        max_files.clamp(1, MAX_ALLOWED_ARCHIVE_FILES)
    };
    let mut out = OutputScanResult {
        file_count: 0,
        total_bytes: 0,
        manifest: Vec::new(),
        truncated: false,
        scanned_at: chrono::Utc::now().to_rfc3339(),
    };
    let Ok(dir_meta) = fs::symlink_metadata(outputs_dir) else {
        return out;
    };
    if dir_meta.file_type().is_symlink() || !dir_meta.is_dir() {
        return out;
    }
    let Ok(root_canon) = fs::canonicalize(outputs_dir) else {
        return out;
    };
    let mut approx_json_bytes: usize = 2; // "[]"
    walk_outputs_manifest(
        &root_canon,
        &root_canon,
        "",
        effective_max,
        &mut out,
        &mut approx_json_bytes,
    );
    out
}

fn walk_outputs_manifest(
    root_canon: &Path,
    dir: &Path,
    rel_prefix: &str,
    max_files: usize,
    out: &mut OutputScanResult,
    approx_json_bytes: &mut usize,
) {
    let Ok(rd) = fs::read_dir(dir) else { return };
    let mut items: Vec<(String, PathBuf)> = rd
        .flatten()
        .map(|e| (e.file_name().to_string_lossy().into_owned(), e.path()))
        .collect();
    items.sort_by(|a, b| a.0.cmp(&b.0));

    for (name, path) in items {
        if name.contains('/') || name.contains('\\') || name.contains('\0') {
            continue;
        }
        let rel_posix = if rel_prefix.is_empty() {
            name.clone()
        } else {
            format!("{}/{}", rel_prefix, name)
        };
        if validate_safe_rel_path(&rel_posix, false).is_err() {
            continue;
        }
        let Ok(meta) = fs::symlink_metadata(&path) else {
            continue;
        };
        if meta.file_type().is_symlink() {
            continue;
        }
        if meta.is_dir() {
            if let Ok(canon) = ensure_within_canonical_root(root_canon, &path) {
                walk_outputs_manifest(root_canon, &canon, &rel_posix, max_files, out, approx_json_bytes);
            }
        } else if meta.file_type().is_file() {
            let Ok(canon) = ensure_within_canonical_root(root_canon, &path) else {
                continue;
            };
            if !out.truncated && out.manifest.len() >= max_files {
                out.truncated = true;
                out.manifest.clear();
            }
            if out.truncated {
                out.file_count = out.file_count.saturating_add(1);
                out.total_bytes = out.total_bytes.saturating_add(meta.len());
                continue;
            }
            let Ok((sha256, actual_size)) = sha256_regular_file(&canon) else {
                continue;
            };
            out.file_count = out.file_count.saturating_add(1);
            out.total_bytes = out.total_bytes.saturating_add(actual_size);
            let mime_type = guess_mime(&name).to_string();
            // Estimate JSON overhead for this entry to avoid oversized WS frames.
            let est_len = rel_posix.len() + mime_type.len() + sha256.len() + 96;
            *approx_json_bytes = approx_json_bytes.saturating_add(est_len);
            if *approx_json_bytes > MAX_MANIFEST_JSON_BYTES {
                out.truncated = true;
                out.manifest.clear();
                continue;
            }
            out.manifest.push(ArtifactManifestEntry {
                path: rel_posix,
                size_bytes: actual_size,
                mime_type,
                sha256,
            });
        }
    }
}

/// Uploads a batch of output files via presigned PUT URLs with redirects disabled,
/// strict path/symlink/regular-file/size checks, bounded concurrency, exponential
/// backoff retries, and mid-read file mutation detection. Never logs presigned URLs.
pub async fn upload_archive_batch(
    outputs_dir: &Path,
    files: Vec<ArchiveArtifactFile>,
    concurrency: usize,
    max_retries: usize,
    retry_base_backoff: Duration,
    progress_tx: Option<mpsc::Sender<ArchiveProgress>>,
) -> ArchiveBatchResult {
    let total_files = files.len();
    if total_files == 0 {
        return ArchiveBatchResult {
            ok: true,
            uploaded_files: 0,
            error: String::new(),
            failed_files: Vec::new(),
        };
    }

    let root_canon = match fs::symlink_metadata(outputs_dir) {
        Ok(m) if m.file_type().is_symlink() => {
            return ArchiveBatchResult {
                ok: false,
                uploaded_files: 0,
                error: "outputs directory must not be a symlink".to_string(),
                failed_files: files
                    .into_iter()
                    .map(|f| ArchiveFailedFile {
                        rel_path: f.rel_path,
                        error: "outputs directory must not be a symlink".to_string(),
                    })
                    .collect(),
            };
        }
        Ok(m) if !m.is_dir() => {
            return ArchiveBatchResult {
                ok: false,
                uploaded_files: 0,
                error: "outputs path is not a directory".to_string(),
                failed_files: files
                    .into_iter()
                    .map(|f| ArchiveFailedFile {
                        rel_path: f.rel_path,
                        error: "outputs path is not a directory".to_string(),
                    })
                    .collect(),
            };
        }
        Ok(_) => match fs::canonicalize(outputs_dir) {
            Ok(p) => p,
            Err(_) => {
                return ArchiveBatchResult {
                    ok: false,
                    uploaded_files: 0,
                    error: "outputs directory inaccessible".to_string(),
                    failed_files: files
                        .into_iter()
                        .map(|f| ArchiveFailedFile {
                            rel_path: f.rel_path,
                            error: "outputs directory inaccessible".to_string(),
                        })
                        .collect(),
                };
            }
        },
        Err(_) => {
            return ArchiveBatchResult {
                ok: false,
                uploaded_files: 0,
                error: "outputs directory not found".to_string(),
                failed_files: files
                    .into_iter()
                    .map(|f| ArchiveFailedFile {
                        rel_path: f.rel_path,
                        error: "outputs directory not found".to_string(),
                    })
                    .collect(),
            };
        }
    };

    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(3600))
        .redirect(reqwest::redirect::Policy::none())
        .build()
    {
        Ok(c) => c,
        Err(_) => {
            return ArchiveBatchResult {
                ok: false,
                uploaded_files: 0,
                error: "failed to build HTTP client".to_string(),
                failed_files: files
                    .into_iter()
                    .map(|f| ArchiveFailedFile {
                        rel_path: f.rel_path,
                        error: "failed to build HTTP client".to_string(),
                    })
                    .collect(),
            };
        }
    };

    let total_bytes: u64 = files
        .iter()
        .fold(0u64, |acc, f| acc.saturating_add(f.size_bytes));
    let uploaded_files = std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let uploaded_bytes = std::sync::Arc::new(std::sync::atomic::AtomicU64::new(0));
    let effective_conc = concurrency.max(1);

    let results: Vec<(String, u64, Result<(), String>)> = futures_util::stream::iter(files)
        .map(|entry| {
            let root = root_canon.clone();
            let cli = client.clone();
            let uf = uploaded_files.clone();
            let ub = uploaded_bytes.clone();
            let ptx = progress_tx.clone();
            async move {
                let rel_path = entry.rel_path.clone();
                let sz = entry.size_bytes;
                let res =
                    upload_single_presigned_file(&cli, &root, &entry, max_retries, retry_base_backoff)
                        .await;
                if res.is_ok() {
                    let done_files = uf.fetch_add(1, std::sync::atomic::Ordering::SeqCst) + 1;
                    let done_bytes = ub.fetch_add(sz, std::sync::atomic::Ordering::SeqCst) + sz;
                    if let Some(tx) = ptx {
                        let _ = tx
                            .send(ArchiveProgress {
                                uploaded_files: done_files,
                                total_files,
                                uploaded_bytes: done_bytes,
                                total_bytes,
                            })
                            .await;
                    }
                }
                (rel_path, sz, res)
            }
        })
        .buffer_unordered(effective_conc)
        .collect()
        .await;

    let mut failed_files = Vec::new();
    let mut ok_count = 0usize;
    for (rel_path, _sz, res) in results {
        match res {
            Ok(()) => ok_count += 1,
            Err(error) => failed_files.push(ArchiveFailedFile { rel_path, error }),
        }
    }
    let ok = failed_files.is_empty();
    let error = if ok {
        String::new()
    } else {
        format!("{} of {} files failed to archive", failed_files.len(), total_files)
    };
    ArchiveBatchResult {
        ok,
        uploaded_files: ok_count,
        error,
        failed_files,
    }
}

async fn upload_single_presigned_file(
    client: &reqwest::Client,
    root_canon: &Path,
    entry: &ArchiveArtifactFile,
    max_retries: usize,
    retry_base_backoff: Duration,
) -> Result<(), String> {
    if entry.rel_path.contains('\\') {
        return Err("invalid path: backslash disallowed".to_string());
    }
    let rel = validate_safe_rel_path(&entry.rel_path, false)?;
    check_no_symlink_components(root_canon, &rel)?;
    let target = ensure_within_canonical_root(root_canon, &root_canon.join(&rel))?;
    agent_common::ota::validate_presigned_url(&entry.upload_url)?;

    let content_type_raw = if entry.content_type.trim().is_empty() {
        "application/octet-stream"
    } else {
        entry.content_type.trim()
    };
    let content_type_val = reqwest::header::HeaderValue::from_str(content_type_raw)
        .map_err(|_| "invalid content_type header".to_string())?;
    let content_disposition_val = if entry.content_disposition.trim().is_empty() {
        None
    } else {
        Some(
            reqwest::header::HeaderValue::from_str(entry.content_disposition.trim())
                .map_err(|_| "invalid content_disposition header".to_string())?,
        )
    };

    // Pre-flight regular file and size check before issuing HTTP requests.
    {
        let (_f, initial_len) = open_regular_file_nofollow(&target)?;
        if initial_len != entry.size_bytes {
            return Err(format!(
                "file size mismatch: expected {}, got {}",
                entry.size_bytes, initial_len
            ));
        }
    }

    let expected_size = entry.size_bytes;
    let mut last_err = String::new();
    for attempt in 0..=max_retries {
        if attempt > 0 {
            let mult = 1u32.checked_shl((attempt - 1).min(10) as u32).unwrap_or(1024);
            let delay = retry_base_backoff.saturating_mul(mult);
            tokio::time::sleep(delay).await;
        }

        // Re-open with O_NOFOLLOW and verify size on every attempt.
        let (file, open_len) = open_regular_file_nofollow(&target)?;
        if open_len != expected_size {
            return Err(format!(
                "file size mismatch: expected {}, got {}",
                expected_size, open_len
            ));
        }

        let (tx, rx) = mpsc::channel::<Result<Vec<u8>, io::Error>>(8);
        let producer = tokio::task::spawn_blocking(move || -> Result<(), String> {
            let mut f = file;
            let mut buf = vec![0u8; IO_CHUNK];
            let mut read_total: u64 = 0;
            loop {
                let n = match f.read(&mut buf) {
                    Ok(n) => n,
                    Err(e) => {
                        let msg = format!("file read error: {}", e.kind());
                        let _ = tx.blocking_send(Err(io::Error::new(e.kind(), msg.clone())));
                        return Err(msg);
                    }
                };
                if n == 0 {
                    break;
                }
                read_total = read_total.saturating_add(n as u64);
                if read_total > expected_size {
                    let msg = "file size changed during upload".to_string();
                    let _ = tx.blocking_send(Err(io::Error::new(
                        io::ErrorKind::InvalidData,
                        msg.clone(),
                    )));
                    return Err(msg);
                }
                if tx.blocking_send(Ok(buf[..n].to_vec())).is_err() {
                    return Err("upload stream closed early".to_string());
                }
            }
            let after_len = f.metadata().map(|m| m.len()).ok();
            if read_total != expected_size || after_len != Some(expected_size) {
                let msg = "file size changed during upload".to_string();
                let _ = tx.blocking_send(Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    msg.clone(),
                )));
                return Err(msg);
            }
            Ok(())
        });

        let body_stream =
            futures_util::stream::unfold(rx, |mut rx| async move { rx.recv().await.map(|i| (i, rx)) });

        let mut req = client
            .put(&entry.upload_url)
            .header(reqwest::header::CONTENT_TYPE, content_type_val.clone())
            .header(reqwest::header::CONTENT_LENGTH, expected_size)
            .body(reqwest::Body::wrap_stream(body_stream));
        if let Some(ref disp) = content_disposition_val {
            req = req.header(reqwest::header::CONTENT_DISPOSITION, disp.clone());
        }

        let send_res = req.send().await;
        match send_res {
            Ok(resp) => {
                let status = resp.status();
                if status.is_redirection() {
                    producer.abort();
                    return Err("artifact upload: HTTP redirect rejected".to_string());
                }
                let prod_res = producer
                    .await
                    .map_err(|_| "artifact upload producer task failed".to_string())?;
                if let Err(pe) = prod_res {
                    if pe.contains("file size changed") {
                        return Err(pe);
                    }
                    last_err = pe;
                    continue;
                }
                if status.is_success() {
                    return Ok(());
                }
                let err_msg = format!("artifact upload: HTTP {}", status.as_u16());
                let retryable = status.is_server_error()
                    || status == reqwest::StatusCode::REQUEST_TIMEOUT
                    || status == reqwest::StatusCode::TOO_MANY_REQUESTS;
                if !retryable {
                    return Err(err_msg);
                }
                last_err = err_msg;
            }
            Err(e) => {
                if e.is_redirect() {
                    producer.abort();
                    return Err("artifact upload: HTTP redirect rejected".to_string());
                }
                let prod_res = producer.await.ok();
                if let Some(Err(ref pe)) = prod_res {
                    if pe.contains("file size changed") {
                        return Err(pe.clone());
                    }
                }
                let retryable = e.is_timeout() || e.is_connect() || e.is_body();
                let err_msg = sanitize_reqwest_error("artifact upload", &e);
                if !retryable {
                    return Err(err_msg);
                }
                last_err = err_msg;
            }
        }
    }
    Err(if last_err.is_empty() {
        "artifact upload failed after retries".to_string()
    } else {
        last_err
    })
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

    async fn read_http_request(sock: &mut tokio::net::TcpStream) -> (String, String, Vec<u8>) {
        let mut buf = Vec::new();
        let mut tmp = [0u8; 4096];
        let header_end = loop {
            let n = sock.read(&mut tmp).await.unwrap();
            if n == 0 {
                break None;
            }
            buf.extend_from_slice(&tmp[..n]);
            if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                break Some(pos + 4);
            }
        };
        let Some(end) = header_end else {
            return (String::new(), String::new(), Vec::new());
        };
        let header_text = String::from_utf8_lossy(&buf[..end]).into_owned();
        let first_line = header_text.lines().next().unwrap_or("").to_string();
        let content_length = header_text
            .lines()
            .find_map(|l| {
                let lower = l.to_ascii_lowercase();
                lower
                    .strip_prefix("content-length:")
                    .and_then(|v| v.trim().parse::<usize>().ok())
            })
            .unwrap_or(0);
        let mut body = buf[end..].to_vec();
        while body.len() < content_length {
            let n = sock.read(&mut tmp).await.unwrap();
            if n == 0 {
                break;
            }
            body.extend_from_slice(&tmp[..n]);
        }
        body.truncate(content_length);
        (first_line, header_text, body)
    }

    fn try_create_file_symlink(target: &Path, link: &Path) -> bool {
        #[cfg(unix)]
        {
            std::os::unix::fs::symlink(target, link).is_ok()
        }
        #[cfg(windows)]
        {
            std::os::windows::fs::symlink_file(target, link).is_ok()
        }
    }

    #[tokio::test]
    async fn presigned_bundle_download_verifies_sha_and_rejects_redirect_and_auth_leak() {
        let payload = b"hello presigned cos bundle payload".to_vec();
        let good_sha = hex::encode(Sha256::digest(&payload));
        let bad_sha = "0".repeat(64);

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let payload_srv = payload.clone();
        let server = tokio::spawn(async move {
            // Request 1: valid 200 OK
            let (mut sock, _) = listener.accept().await.unwrap();
            let (_line, headers, _body) = read_http_request(&mut sock).await;
            let lower = headers.to_ascii_lowercase();
            assert!(!lower.contains("x-node-id:"), "must not leak X-Node-ID to presigned URL");
            assert!(!lower.contains("authorization:"), "must not leak Authorization to presigned URL");
            let resp_hdr = format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\n\r\n",
                payload_srv.len()
            );
            sock.write_all(resp_hdr.as_bytes()).await.unwrap();
            sock.write_all(&payload_srv).await.unwrap();
            let _ = sock.shutdown().await;

            // Request 2: SHA mismatch (same 200 OK body)
            let (mut sock, _) = listener.accept().await.unwrap();
            let _ = read_http_request(&mut sock).await;
            let resp_hdr = format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\n\r\n",
                payload_srv.len()
            );
            sock.write_all(resp_hdr.as_bytes()).await.unwrap();
            sock.write_all(&payload_srv).await.unwrap();
            let _ = sock.shutdown().await;

            // Request 3: 302 redirect (must be rejected)
            let (mut sock, _) = listener.accept().await.unwrap();
            let _ = read_http_request(&mut sock).await;
            sock.write_all(
                b"HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:1/evil\r\nContent-Length: 0\r\n\r\n",
            )
            .await
            .unwrap();
            let _ = sock.shutdown().await;

            // Request 4: 403 error with secret query param (must not leak URL)
            let (mut sock, _) = listener.accept().await.unwrap();
            let _ = read_http_request(&mut sock).await;
            sock.write_all(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
                .await
                .unwrap();
            let _ = sock.shutdown().await;
        });

        let dir = make_temp_dir("presigned-dl");
        let secret_url = format!("http://{}/bucket/b1.zip?q-signature=SUPERSECRET123", addr);

        // 1. Success
        let ok_dest = dir.join("ok.zip");
        let (got_sha, got_size) =
            download_presigned_bundle_streaming(&secret_url, &good_sha, &ok_dest, 1024 * 1024)
                .await
                .unwrap();
        assert_eq!(got_sha, good_sha);
        assert_eq!(got_size, payload.len() as u64);
        assert_eq!(fs::read(&ok_dest).unwrap(), payload);
        assert!(verify_cached_bundle_sha256(&ok_dest, &good_sha).unwrap());
        assert!(!verify_cached_bundle_sha256(&ok_dest, &bad_sha).unwrap());

        // 2. SHA-256 mismatch cleans up .part and does not write dest
        let bad_dest = dir.join("bad.zip");
        let err = download_presigned_bundle_streaming(&secret_url, &bad_sha, &bad_dest, 1024 * 1024)
            .await
            .unwrap_err();
        assert!(err.contains("SHA-256 mismatch"), "unexpected error: {}", err);
        assert!(!err.contains("SUPERSECRET123"), "URL leaked in error: {}", err);
        assert!(!bad_dest.exists());

        // 3. Redirect rejected without leaking URL
        let redir_dest = dir.join("redir.zip");
        let err =
            download_presigned_bundle_streaming(&secret_url, &good_sha, &redir_dest, 1024 * 1024)
                .await
                .unwrap_err();
        assert!(err.contains("redirect rejected"), "unexpected error: {}", err);
        assert!(!err.contains("SUPERSECRET123"), "URL leaked in error: {}", err);
        assert!(!redir_dest.exists());

        // 4. 403 does not leak query signature
        let deny_dest = dir.join("deny.zip");
        let err =
            download_presigned_bundle_streaming(&secret_url, &good_sha, &deny_dest, 1024 * 1024)
                .await
                .unwrap_err();
        assert!(err.contains("403"), "unexpected error: {}", err);
        assert!(!err.contains("SUPERSECRET123"), "URL leaked in error: {}", err);

        // No leftover .part files
        let leftover: Vec<_> = fs::read_dir(&dir)
            .unwrap()
            .flatten()
            .filter(|e| e.file_name().to_string_lossy().ends_with(".part"))
            .collect();
        assert!(leftover.is_empty());

        let _ = server.await;
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn scan_outputs_manifest_truncates_and_skips_symlinks() {
        let dir = make_temp_dir("manifest");
        let outputs = dir.join("outputs");
        fs::create_dir_all(outputs.join("sub")).unwrap();
        let outside = dir.join("outside.txt");
        fs::write(&outside, b"secret").unwrap();
        fs::write(outputs.join("a.txt"), b"alpha").unwrap();
        fs::write(outputs.join("sub/b.png"), b"pngdata").unwrap();
        fs::write(outputs.join("page.html"), b"<script>alert(1)</script>").unwrap();

        let symlink_created = try_create_file_symlink(&outside, &outputs.join("leak.txt"));

        // Non-truncated scan
        let scan = scan_outputs_manifest(&outputs, 10);
        assert!(!scan.truncated);
        assert_eq!(scan.file_count, 3);
        assert_eq!(scan.manifest.len(), 3);
        assert_eq!(scan.manifest[0].path, "a.txt");
        assert_eq!(scan.manifest[0].size_bytes, 5);
        assert_eq!(scan.manifest[0].mime_type, "text/plain");
        assert_eq!(
            scan.manifest[0].sha256,
            hex::encode(Sha256::digest(b"alpha"))
        );
        // Active HTML must stay application/octet-stream
        let html_entry = scan.manifest.iter().find(|e| e.path == "page.html").unwrap();
        assert_eq!(html_entry.mime_type, "application/octet-stream");
        if symlink_created {
            assert!(scan.manifest.iter().all(|e| e.path != "leak.txt"));
        }

        // Truncation cap: 3 files > cap of 2 => truncated = true, manifest emptied
        let trunc = scan_outputs_manifest(&outputs, 2);
        assert!(trunc.truncated);
        assert_eq!(trunc.file_count, 3);
        assert!(trunc.manifest.is_empty());

        let _ = fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn presigned_put_batch_retries_reports_progress_and_rejects_redirect() {
        use std::sync::atomic::{AtomicUsize, Ordering};
        use std::sync::Arc;

        let dir = make_temp_dir("put-batch");
        let outputs = dir.join("outputs");
        fs::create_dir_all(outputs.join("nested")).unwrap();
        fs::write(outputs.join("ok.txt"), b"hello").unwrap();
        fs::write(outputs.join("nested/retry.bin"), b"retry-me!").unwrap();
        fs::write(outputs.join("redir.bin"), b"nope").unwrap();

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let retry_hits = Arc::new(AtomicUsize::new(0));
        let retry_hits_srv = retry_hits.clone();

        let server = tokio::spawn(async move {
            loop {
                let Ok((mut sock, _)) = listener.accept().await else {
                    break;
                };
                let rh = retry_hits_srv.clone();
                tokio::spawn(async move {
                    let (line, headers, body) = read_http_request(&mut sock).await;
                    let lower = headers.to_ascii_lowercase();
                    assert!(!lower.contains("x-node-id:"));
                    assert!(!lower.contains("authorization:"));

                    if line.contains("/ok.txt") {
                        assert_eq!(body, b"hello");
                        assert!(lower.contains("content-type: text/plain"));
                        assert!(lower.contains("content-disposition: attachment"));
                        sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
                            .await
                            .unwrap();
                    } else if line.contains("/retry.bin") {
                        let attempt = rh.fetch_add(1, Ordering::SeqCst);
                        if attempt < 2 {
                            sock.write_all(
                                b"HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n",
                            )
                            .await
                            .unwrap();
                        } else {
                            assert_eq!(body, b"retry-me!");
                            sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
                                .await
                                .unwrap();
                        }
                    } else if line.contains("/redir.bin") {
                        sock.write_all(
                            b"HTTP/1.1 307 Temporary Redirect\r\nLocation: http://127.0.0.1:1/steal\r\nContent-Length: 0\r\n\r\n",
                        )
                        .await
                        .unwrap();
                    } else {
                        sock.write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
                            .await
                            .unwrap();
                    }
                    let _ = sock.shutdown().await;
                });
            }
        });

        let (ptx, mut prx) = mpsc::channel(16);
        let batch = vec![
            ArchiveArtifactFile {
                rel_path: "ok.txt".to_string(),
                upload_url: format!("http://{}/ok.txt?sig=SECRET_A", addr),
                size_bytes: 5,
                content_type: "text/plain".to_string(),
                content_disposition: "attachment".to_string(),
            },
            ArchiveArtifactFile {
                rel_path: "nested/retry.bin".to_string(),
                upload_url: format!("http://{}/retry.bin?sig=SECRET_B", addr),
                size_bytes: 9,
                content_type: "application/octet-stream".to_string(),
                content_disposition: "attachment".to_string(),
            },
            ArchiveArtifactFile {
                rel_path: "redir.bin".to_string(),
                upload_url: format!("http://{}/redir.bin?sig=SECRET_C", addr),
                size_bytes: 4,
                content_type: "application/octet-stream".to_string(),
                content_disposition: "attachment".to_string(),
            },
            ArchiveArtifactFile {
                rel_path: "../escape.txt".to_string(),
                upload_url: format!("http://{}/escape?sig=SECRET_D", addr),
                size_bytes: 4,
                content_type: "application/octet-stream".to_string(),
                content_disposition: String::new(),
            },
        ];

        let res = upload_archive_batch(
            &outputs,
            batch,
            DEFAULT_ARCHIVE_CONCURRENCY,
            3,
            Duration::from_millis(10),
            Some(ptx),
        )
        .await;

        assert!(!res.ok);
        assert_eq!(res.uploaded_files, 2);
        assert_eq!(retry_hits.load(Ordering::SeqCst), 3);
        assert_eq!(res.failed_files.len(), 2);

        let redir_err = res
            .failed_files
            .iter()
            .find(|f| f.rel_path == "redir.bin")
            .unwrap();
        assert!(redir_err.error.contains("redirect rejected"));
        assert!(!redir_err.error.contains("SECRET_C"));

        let trav_err = res
            .failed_files
            .iter()
            .find(|f| f.rel_path == "../escape.txt")
            .unwrap();
        assert!(trav_err.error.contains("traversal"));

        let mut progress_events = Vec::new();
        while let Ok(p) = prx.try_recv() {
            progress_events.push(p);
        }
        assert_eq!(progress_events.len(), 2);
        let last = progress_events.last().unwrap();
        assert_eq!(last.uploaded_files, 2);
        assert_eq!(last.total_files, 4);
        assert_eq!(last.uploaded_bytes, 14);
        assert_eq!(last.total_bytes, 22);

        server.abort();
        let _ = fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn presigned_put_rejects_size_mismatch_and_symlink() {
        let dir = make_temp_dir("put-checks");
        let outputs = dir.join("outputs");
        fs::create_dir_all(&outputs).unwrap();
        let outside = dir.join("outside.txt");
        fs::write(&outside, b"12345").unwrap();
        fs::write(outputs.join("real.txt"), b"12345").unwrap();
        let has_symlink = try_create_file_symlink(&outside, &outputs.join("link.txt"));

        let mut files = vec![ArchiveArtifactFile {
            rel_path: "real.txt".to_string(),
            upload_url: "http://127.0.0.1:1/never".to_string(),
            size_bytes: 99,
            content_type: "text/plain".to_string(),
            content_disposition: String::new(),
        }];
        if has_symlink {
            files.push(ArchiveArtifactFile {
                rel_path: "link.txt".to_string(),
                upload_url: "http://127.0.0.1:1/never".to_string(),
                size_bytes: 5,
                content_type: "text/plain".to_string(),
                content_disposition: String::new(),
            });
        }

        let res = upload_archive_batch(&outputs, files, 3, 0, Duration::from_millis(1), None).await;
        assert!(!res.ok);
        assert_eq!(res.uploaded_files, 0);
        assert!(res
            .failed_files
            .iter()
            .find(|f| f.rel_path == "real.txt")
            .unwrap()
            .error
            .contains("size mismatch"));
        if has_symlink {
            assert!(res
                .failed_files
                .iter()
                .find(|f| f.rel_path == "link.txt")
                .unwrap()
                .error
                .contains("symlink"));
        }

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn reads_requirements_txt_from_zip_safely() {
        let dir = std::env::temp_dir().join(format!("infoflow-req-zip-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let zip_path = dir.join("proj.zip");
        {
            let f = File::create(&zip_path).unwrap();
            let mut zw = ZipWriter::new(f);
            let opts = SimpleFileOptions::default();
            zw.start_file("requirements.txt", opts).unwrap();
            zw.write_all(b"genesis-world\nrsl-rl-lib>=2.2.4\n").unwrap();
            zw.start_file("sub/requirements.txt", opts).unwrap();
            zw.write_all(b"numpy>=1.26\n").unwrap();
            zw.finish().unwrap();
        }

        let root_req = read_archive_requirements_txt(&zip_path, "").unwrap().unwrap();
        assert_eq!(root_req.0, "requirements.txt");
        assert!(root_req.1.contains("genesis-world"));

        let sub_req = read_archive_requirements_txt(&zip_path, "sub").unwrap().unwrap();
        assert_eq!(sub_req.0, "sub/requirements.txt");
        assert!(sub_req.1.contains("numpy>=1.26"));

        assert!(read_archive_requirements_txt(&zip_path, "missing").unwrap().is_none());
        assert!(read_archive_requirements_txt(&zip_path, "../escape").is_err());

        let _ = fs::remove_dir_all(&dir);
    }
}
