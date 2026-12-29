use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use serde::Serialize;
use serde_json::Value;
use std::fs;
use std::io::{Read, Write};
use std::path::{Component, Path, PathBuf};

pub const DEFAULT_MAX_FILE_BYTES: usize = 10 * 1024 * 1024;

#[derive(Debug, Serialize)]
pub struct FileEntry {
    pub name: String,
    pub path: String,
    pub is_dir: bool,
    pub is_symlink: bool,
    pub size: u64,
    pub mode: String,
    pub modified_at: i64,
}

fn is_abs_input(raw: &str, p: &Path) -> bool {
    #[cfg(unix)]
    {
        let _ = raw;
        p.is_absolute()
    }
    #[cfg(not(unix))]
    {
        p.is_absolute() || raw.starts_with('/')
    }
}

fn is_root_path(p: &Path) -> bool {
    if p == Path::new("/") || p.parent().is_none() {
        return true;
    }
    !p.components().any(|c| matches!(c, Component::Normal(_)))
}

fn canonical_is_root(p: &Path) -> bool {
    fs::canonicalize(p)
        .map(|canon| is_root_path(&canon))
        .unwrap_or(false)
}

pub fn validate_path(raw: &str) -> Result<PathBuf, String> {
    if raw.contains('\0') {
        return Err("path contains null byte".to_string());
    }
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok(PathBuf::from("/"));
    }
    let p = Path::new(trimmed);
    if !is_abs_input(trimmed, p) {
        return Err("path must be absolute".to_string());
    }

    let mut normalized = PathBuf::new();
    let mut has_prefix = false;
    let mut has_normal = false;

    for comp in p.components() {
        match comp {
            Component::ParentDir => {
                return Err("path must not contain '..'".to_string());
            }
            Component::CurDir => {
                // Normalize away trailing or redundant "." segments.
            }
            Component::Prefix(pref) => {
                has_prefix = true;
                normalized.push(pref.as_os_str());
            }
            Component::RootDir => {
                normalized.push(Component::RootDir.as_os_str());
            }
            Component::Normal(seg) => {
                has_normal = true;
                normalized.push(seg);
            }
        }
    }

    if !has_prefix && !has_normal {
        return Ok(PathBuf::from("/"));
    }

    Ok(normalized)
}

pub fn list_dir(payload: Option<Value>) -> Result<Value, String> {
    let raw = payload
        .as_ref()
        .and_then(|v| v.get("path"))
        .and_then(|v| v.as_str())
        .unwrap_or("/");
    let dir = validate_path(raw)?;
    let rd = fs::read_dir(&dir)
        .map_err(|e| format!("failed to list {}: {}", dir.display(), e))?;

    let mut entries = Vec::new();
    for item in rd.flatten() {
        let name = item.file_name().to_string_lossy().into_owned();
        let full = item.path();
        let meta = match fs::symlink_metadata(&full) {
            Ok(m) => m,
            Err(_) => continue,
        };
        let is_symlink = meta.file_type().is_symlink();
        let is_dir = if is_symlink {
            fs::metadata(&full).map(|m| m.is_dir()).unwrap_or(false)
        } else {
            meta.is_dir()
        };
        #[cfg(unix)]
        let mode = {
            use std::os::unix::fs::PermissionsExt;
            format!("{:o}", meta.permissions().mode() & 0o7777)
        };
        #[cfg(not(unix))]
        let mode = "644".to_string();

        let modified_at = meta
            .modified()
            .ok()
            .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0);

        entries.push(FileEntry {
            name,
            path: full.to_string_lossy().into_owned(),
            is_dir,
            is_symlink,
            size: meta.len(),
            mode,
            modified_at,
        });
    }
    entries.sort_by(|a, b| b.is_dir.cmp(&a.is_dir).then_with(|| a.name.cmp(&b.name)));
    serde_json::to_value(serde_json::json!({
        "path": dir.to_string_lossy(),
        "entries": entries,
    }))
    .map_err(|e| e.to_string())
}

pub fn read_file(payload: Option<Value>) -> Result<Value, String> {
    let raw = payload
        .as_ref()
        .and_then(|v| v.get("path"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "path is required".to_string())?;
    let max_bytes = payload
        .as_ref()
        .and_then(|v| v.get("max_bytes"))
        .and_then(|v| v.as_u64())
        .map(|n| usize::try_from(n).unwrap_or(usize::MAX))
        .unwrap_or(DEFAULT_MAX_FILE_BYTES)
        .min(DEFAULT_MAX_FILE_BYTES);

    let p = validate_path(raw)?;
    let pre_meta = fs::metadata(&p).map_err(|e| format!("stat failed: {}", e))?;
    if pre_meta.is_dir() {
        return Err("cannot read directory as file".to_string());
    }
    if !pre_meta.is_file() {
        return Err("cannot read special or non-regular file".to_string());
    }

    let mut opts = fs::OpenOptions::new();
    opts.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.custom_flags(libc::O_NONBLOCK);
    }
    let file = opts
        .open(&p)
        .map_err(|e| format!("open failed: {}", e))?;

    // Re-check metadata on the opened descriptor to prevent TOCTOU swaps to special files.
    let meta = file
        .metadata()
        .map_err(|e| format!("stat failed: {}", e))?;
    if meta.is_dir() {
        return Err("cannot read directory as file".to_string());
    }
    if !meta.is_file() {
        return Err("cannot read special or non-regular file".to_string());
    }
    if meta.len() > max_bytes as u64 {
        return Err(format!("file exceeds max readable size ({} bytes)", max_bytes));
    }

    let mut bytes = Vec::new();
    let limit = (max_bytes as u64).saturating_add(1);
    file.take(limit)
        .read_to_end(&mut bytes)
        .map_err(|e| format!("read failed: {}", e))?;
    if bytes.len() > max_bytes {
        return Err(format!("file exceeds max readable size ({} bytes)", max_bytes));
    }

    let name = p
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_default();
    let is_text = !bytes.contains(&0);
    let content_text = if is_text {
        String::from_utf8(bytes.clone()).ok()
    } else {
        None
    };

    Ok(serde_json::json!({
        "path": p.to_string_lossy(),
        "name": name,
        "size": bytes.len(),
        "is_text": content_text.is_some(),
        "content_b64": B64.encode(&bytes),
        "content_text": content_text,
    }))
}

pub fn write_file(payload: Option<Value>) -> Result<Value, String> {
    let p_raw = payload
        .as_ref()
        .and_then(|v| v.get("path"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "path is required".to_string())?;
    let b64 = payload
        .as_ref()
        .and_then(|v| v.get("content_b64"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "content_b64 is required".to_string())?;
    #[cfg_attr(not(unix), allow(unused_variables))]
    let mode_octal = payload
        .as_ref()
        .and_then(|v| v.get("mode_octal"))
        .and_then(|v| v.as_str())
        .unwrap_or("");

    let p = validate_path(p_raw)?;
    if is_root_path(&p) || canonical_is_root(&p) {
        return Err("cannot overwrite root directory".to_string());
    }
    let bytes = B64
        .decode(b64)
        .map_err(|e| format!("invalid base64 content: {}", e))?;
    if bytes.len() > DEFAULT_MAX_FILE_BYTES {
        return Err("file exceeds 10 MiB limit".to_string());
    }

    if let Some(parent) = p.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent).map_err(|e| format!("mkdir parent failed: {}", e))?;
        }
    }

    #[cfg(unix)]
    let explicit_mode: Option<u32> = if !mode_octal.trim().is_empty() {
        let parsed = u32::from_str_radix(mode_octal.trim(), 8)
            .map_err(|_| format!("invalid mode_octal: {}", mode_octal))?;
        Some(parsed & 0o7777)
    } else {
        None
    };

    #[cfg(unix)]
    let create_mode: u32 = explicit_mode
        .or_else(|| {
            use std::os::unix::fs::PermissionsExt;
            fs::metadata(&p)
                .ok()
                .map(|m| m.permissions().mode() & 0o7777)
        })
        .unwrap_or(0o644);

    let fname = p
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("file");
    let tmp_name = format!(".{}.if_tmp.{}", fname, uuid::Uuid::new_v4());
    let tmp = match p.parent() {
        Some(parent) if !parent.as_os_str().is_empty() => parent.join(tmp_name),
        _ => PathBuf::from(tmp_name),
    };

    let mut opts = fs::OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(create_mode).custom_flags(libc::O_NOFOLLOW);
    }
    let mut f = opts
        .open(&tmp)
        .map_err(|e| format!("create temp file failed: {}", e))?;

    let write_res: Result<(), String> = (|| {
        #[cfg(unix)]
        if let Some(mode) = explicit_mode {
            use std::os::unix::fs::PermissionsExt;
            f.set_permissions(fs::Permissions::from_mode(mode))
                .map_err(|e| format!("set permissions failed: {}", e))?;
        }
        f.write_all(&bytes)
            .map_err(|e| format!("write failed: {}", e))?;
        f.sync_all().map_err(|e| format!("sync failed: {}", e))?;
        Ok(())
    })();
    drop(f);

    if let Err(e) = write_res {
        let _ = fs::remove_file(&tmp);
        return Err(e);
    }

    fs::rename(&tmp, &p).map_err(|e| {
        let _ = fs::remove_file(&tmp);
        format!("rename failed: {}", e)
    })?;
    Ok(serde_json::json!({ "path": p.to_string_lossy(), "size": bytes.len() }))
}

pub fn mkdir(payload: Option<Value>) -> Result<Value, String> {
    let raw = payload
        .as_ref()
        .and_then(|v| v.get("path"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "path is required".to_string())?;
    let p = validate_path(raw)?;
    if is_root_path(&p) || canonical_is_root(&p) {
        return Err("invalid directory path".to_string());
    }
    fs::create_dir_all(&p).map_err(|e| format!("mkdir failed: {}", e))?;
    Ok(serde_json::json!({ "path": p.to_string_lossy() }))
}

pub fn rename_path(payload: Option<Value>) -> Result<Value, String> {
    let from = validate_path(
        payload
            .as_ref()
            .and_then(|v| v.get("from"))
            .and_then(|v| v.as_str())
            .ok_or_else(|| "from is required".to_string())?,
    )?;
    let to = validate_path(
        payload
            .as_ref()
            .and_then(|v| v.get("to"))
            .and_then(|v| v.as_str())
            .ok_or_else(|| "to is required".to_string())?,
    )?;
    if is_root_path(&from)
        || is_root_path(&to)
        || canonical_is_root(&from)
        || canonical_is_root(&to)
    {
        return Err("cannot rename root directory".to_string());
    }
    fs::rename(&from, &to).map_err(|e| format!("rename failed: {}", e))?;
    Ok(serde_json::json!({ "from": from.to_string_lossy(), "to": to.to_string_lossy() }))
}

pub fn delete_path(payload: Option<Value>) -> Result<Value, String> {
    let raw = payload
        .as_ref()
        .and_then(|v| v.get("path"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "path is required".to_string())?;
    let p = validate_path(raw)?;
    if is_root_path(&p) || canonical_is_root(&p) {
        return Err("refusing to delete root directory".to_string());
    }
    let meta = fs::symlink_metadata(&p).map_err(|e| format!("stat failed: {}", e))?;
    if meta.is_dir() && !meta.file_type().is_symlink() {
        fs::remove_dir_all(&p).map_err(|e| format!("remove dir failed: {}", e))?;
    } else {
        fs::remove_file(&p).map_err(|e| format!("remove file failed: {}", e))?;
    }
    Ok(serde_json::json!({ "deleted": p.to_string_lossy() }))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_validate_path() {
        assert!(validate_path("/tmp/test").is_ok());
        assert!(validate_path("relative/path").is_err());
        assert!(validate_path("/tmp/a\0b").is_err());
        // Path traversal must be rejected
        assert!(validate_path("/tmp/..").is_err());
        assert!(validate_path("/..").is_err());
        assert!(validate_path("/tmp/a/../b").is_err());
        // Trailing slashes and "." segments must be normalized
        assert_eq!(
            validate_path("/tmp/link/").unwrap(),
            validate_path("/tmp/link").unwrap()
        );
        assert_eq!(
            validate_path("/tmp/link/.").unwrap(),
            validate_path("/tmp/link").unwrap()
        );
        assert!(is_root_path(&validate_path("/.").unwrap()));
        assert!(is_root_path(&validate_path("///").unwrap()));
    }

    #[test]
    fn test_refuse_delete_root() {
        for raw in ["/", "/.", "///", "/./."] {
            let err = delete_path(Some(serde_json::json!({ "path": raw }))).unwrap_err();
            assert!(
                err.contains("refusing to delete root"),
                "unexpected error for {}: {}",
                raw,
                err
            );
        }
        for traversal in ["/tmp/..", "/.."] {
            assert!(delete_path(Some(serde_json::json!({ "path": traversal }))).is_err());
        }
    }

    #[test]
    fn test_write_read_delete_roundtrip_and_size_limit() {
        let dir = std::env::temp_dir().join(format!("infoflow-files-test-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let file_path = dir.join("sample.txt");
        let path_str = file_path.to_string_lossy().into_owned();

        let content = b"hello infoflow";
        let w = write_file(Some(serde_json::json!({
            "path": path_str,
            "content_b64": B64.encode(content),
            "mode_octal": "0600"
        })))
        .unwrap();
        assert_eq!(w["size"], content.len());

        // No temp files leaked in directory
        for entry in fs::read_dir(&dir).unwrap().flatten() {
            let name = entry.file_name().to_string_lossy().into_owned();
            assert!(!name.contains(".if_tmp."), "leaked temp file: {}", name);
        }

        let r = read_file(Some(serde_json::json!({ "path": path_str }))).unwrap();
        assert_eq!(r["content_text"], "hello infoflow");

        // Enforce max_bytes
        let too_big = read_file(Some(serde_json::json!({
            "path": path_str,
            "max_bytes": 4
        })));
        assert!(too_big.is_err());

        // Delete file
        delete_path(Some(serde_json::json!({ "path": path_str }))).unwrap();
        assert!(!file_path.exists());

        let _ = fs::remove_dir_all(&dir);
    }

    #[cfg(unix)]
    #[test]
    fn test_refuse_delete_symlink_to_root_and_special_file_read() {
        let dir = std::env::temp_dir().join(format!("infoflow-unix-files-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let link = dir.join("rootlink");
        std::os::unix::fs::symlink("/", &link).unwrap();

        for suffix in ["", "/", "/."] {
            let target = format!("{}{}", link.display(), suffix);
            let err = delete_path(Some(serde_json::json!({ "path": target }))).unwrap_err();
            assert!(
                err.contains("refusing to delete root"),
                "unexpected error for {}: {}",
                target,
                err
            );
        }

        let dev_zero = read_file(Some(serde_json::json!({ "path": "/dev/zero" })));
        assert!(dev_zero.is_err());

        let _ = fs::remove_file(&link);
        let _ = fs::remove_dir_all(&dir);
    }
}
