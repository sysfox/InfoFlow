use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use serde::Serialize;
use serde_json::Value;
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

const DEFAULT_MAX_FILE_BYTES: usize = 10 * 1024 * 1024;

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

pub fn validate_path(raw: &str) -> Result<PathBuf, String> {
    if raw.contains('\0') {
        return Err("path contains null byte".to_string());
    }
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok(PathBuf::from("/"));
    }
    let p = Path::new(trimmed);
    if !p.is_absolute() {
        return Err("path must be absolute".to_string());
    }
    Ok(p.to_path_buf())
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
        .map(|n| n as usize)
        .unwrap_or(DEFAULT_MAX_FILE_BYTES)
        .min(DEFAULT_MAX_FILE_BYTES);

    let p = validate_path(raw)?;
    let meta = fs::metadata(&p).map_err(|e| format!("stat failed: {}", e))?;
    if meta.is_dir() {
        return Err("cannot read directory as file".to_string());
    }
    if meta.len() as usize > max_bytes {
        return Err(format!("file exceeds max readable size ({} bytes)", max_bytes));
    }
    let bytes = fs::read(&p).map_err(|e| format!("read failed: {}", e))?;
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
    let mode_octal = payload
        .as_ref()
        .and_then(|v| v.get("mode_octal"))
        .and_then(|v| v.as_str())
        .unwrap_or("");

    let p = validate_path(p_raw)?;
    if p == Path::new("/") {
        return Err("cannot overwrite root directory".to_string());
    }
    let bytes = B64
        .decode(b64)
        .map_err(|e| format!("invalid base64 content: {}", e))?;
    if bytes.len() > DEFAULT_MAX_FILE_BYTES {
        return Err("file exceeds 10 MiB limit".to_string());
    }

    if let Some(parent) = p.parent() {
        fs::create_dir_all(parent).map_err(|e| format!("mkdir parent failed: {}", e))?;
    }
    let tmp = PathBuf::from(format!("{}.if_tmp.{}", p.display(), std::process::id()));
    {
        let mut f = fs::File::create(&tmp).map_err(|e| format!("create temp file failed: {}", e))?;
        f.write_all(&bytes).map_err(|e| format!("write failed: {}", e))?;
        f.sync_all().map_err(|e| format!("sync failed: {}", e))?;
    }
    #[cfg(unix)]
    if !mode_octal.trim().is_empty() {
        use std::os::unix::fs::PermissionsExt;
        if let Ok(mode) = u32::from_str_radix(mode_octal.trim(), 8) {
            let _ = fs::set_permissions(&tmp, fs::Permissions::from_mode(mode & 0o7777));
        }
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
    if p == Path::new("/") {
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
    if from == Path::new("/") || to == Path::new("/") {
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
    // Canonical check against deleting "/"
    if p == Path::new("/") || p.parent().is_none() {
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
    }

    #[test]
    fn test_refuse_delete_root() {
        let res = delete_path(Some(serde_json::json!({ "path": "/" })));
        assert!(res.is_err());
    }
}
