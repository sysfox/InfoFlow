use sha2::{Digest, Sha256};

pub const DEFAULT_MAX_UPDATE_BYTES: u64 = 150 * 1024 * 1024;

pub fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0u8;
    for (x, y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    diff == 0
}

pub fn verify_digest_hex(actual_hex: &str, expected_hex: &str) -> Result<(), String> {
    let a = actual_hex.trim().to_ascii_lowercase();
    let e = expected_hex.trim().to_ascii_lowercase();
    if a.len() != 64 || e.len() != 64 || !constant_time_eq(a.as_bytes(), e.as_bytes()) {
        return Err(format!(
            "SHA-256 mismatch: expected {}, got {}",
            expected_hex, actual_hex
        ));
    }
    Ok(())
}

/// RFC 2104 HMAC-SHA256 hex digest with zero extra crate dependencies.
pub fn hmac_sha256_hex(key: &[u8], message: &[u8]) -> String {
    const BLOCK_SIZE: usize = 64;
    let mut key_block = [0u8; BLOCK_SIZE];
    if key.len() > BLOCK_SIZE {
        let mut kh = Sha256::new();
        kh.update(key);
        let d = kh.finalize();
        key_block[..d.len()].copy_from_slice(&d);
    } else {
        key_block[..key.len()].copy_from_slice(key);
    }
    let mut ipad = [0x36u8; BLOCK_SIZE];
    let mut opad = [0x5cu8; BLOCK_SIZE];
    for i in 0..BLOCK_SIZE {
        ipad[i] ^= key_block[i];
        opad[i] ^= key_block[i];
    }
    let mut inner = Sha256::new();
    inner.update(ipad);
    inner.update(message);
    let inner_digest = inner.finalize();

    let mut outer = Sha256::new();
    outer.update(opad);
    outer.update(inner_digest);
    hex::encode(outer.finalize())
}

pub fn validate_download_origin(download_url: &str, master_url: &str) -> Result<(), String> {
    let master = url::Url::parse(master_url.trim())
        .map_err(|e| format!("invalid configured master_url: {}", e))?;
    let dl = url::Url::parse(download_url.trim())
        .map_err(|e| format!("invalid download_url: {}", e))?;

    if !matches!(master.scheme(), "http" | "https") {
        return Err(format!(
            "unsupported master_url scheme: {}",
            master.scheme()
        ));
    }
    if !matches!(dl.scheme(), "http" | "https") {
        return Err(format!("unsupported download_url scheme: {}", dl.scheme()));
    }
    if !dl.username().is_empty() || dl.password().is_some() {
        return Err("refusing download_url with embedded credentials".to_string());
    }
    if master.host().is_none() || dl.host().is_none() {
        return Err("missing host in update URL".to_string());
    }

    let same_origin = dl.scheme() == master.scheme()
        && dl.host() == master.host()
        && dl.port_or_known_default() == master.port_or_known_default();
    if !same_origin {
        return Err(format!(
            "refusing update download from untrusted origin (expected '{}')",
            master_url.trim_end_matches('/')
        ));
    }

    let master_path = master.path().trim_end_matches('/');
    if !master_path.is_empty() {
        let dl_path = dl.path();
        if dl_path != master_path && !dl_path.starts_with(&format!("{}/", master_path)) {
            return Err(format!(
                "refusing update download outside configured master path '{}'",
                master_path
            ));
        }
    }

    Ok(())
}

/// Validates a presigned HTTP(S) URL for direct object storage transfers without
/// restricting origin to `master_url`. Never echoes the URL or query string in errors.
pub fn validate_presigned_url(raw: &str) -> Result<(), String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err("presigned URL is empty".to_string());
    }
    let parsed = url::Url::parse(trimmed).map_err(|_| "invalid presigned URL".to_string())?;
    if !matches!(parsed.scheme(), "http" | "https") {
        return Err("unsupported presigned URL scheme".to_string());
    }
    if !parsed.username().is_empty() || parsed.password().is_some() {
        return Err("presigned URL must not contain embedded credentials".to_string());
    }
    if parsed.host().is_none() {
        return Err("presigned URL is missing host".to_string());
    }
    Ok(())
}

pub fn validate_expected_size(
    size_bytes: i64,
    content_length: Option<u64>,
    max_bytes: u64,
) -> Result<Option<u64>, String> {
    if size_bytes < 0 {
        return Err(format!("invalid negative update size_bytes: {}", size_bytes));
    }
    if let Some(cl) = content_length {
        if cl > max_bytes {
            return Err(format!(
                "update Content-Length ({} bytes) exceeds maximum limit ({} bytes)",
                cl, max_bytes
            ));
        }
    }
    if size_bytes > 0 {
        let expected = size_bytes as u64;
        if expected > max_bytes {
            return Err(format!(
                "declared update size ({} bytes) exceeds maximum limit ({} bytes)",
                expected, max_bytes
            ));
        }
        if let Some(cl) = content_length {
            if cl != expected {
                return Err(format!(
                    "update Content-Length ({}) does not match declared size_bytes ({})",
                    cl, expected
                ));
            }
        }
        Ok(Some(expected))
    } else {
        Ok(None)
    }
}

pub fn verify_smoke_version_output_for(
    binary_name: &str,
    stdout: &str,
    expected_version: &str,
) -> Result<(), String> {
    let expected_ver = expected_version.trim();
    if expected_ver.is_empty() {
        return Err("target update version cannot be empty".to_string());
    }
    let expected_line = format!("{} {}", binary_name, expected_ver);
    let actual = stdout.trim();
    if actual != expected_line {
        return Err(format!(
            "smoke test version mismatch: expected '{}', got '{}'",
            expected_line, actual
        ));
    }
    Ok(())
}

pub fn parse_semver_triplet(raw: &str) -> Option<(u64, u64, u64)> {
    let s = raw
        .trim()
        .strip_prefix('v')
        .or_else(|| raw.trim().strip_prefix('V'))
        .unwrap_or(raw.trim());
    let mut parts = s.split('.');
    let major = parts.next()?.parse::<u64>().ok()?;
    let minor = parts.next()?.parse::<u64>().ok()?;
    let patch = parts.next()?.parse::<u64>().ok()?;
    if parts.next().is_some() {
        return None;
    }
    Some((major, minor, patch))
}

pub fn is_semver_newer(candidate: &str, current: &str) -> bool {
    match (parse_semver_triplet(candidate), parse_semver_triplet(current)) {
        (Some(cand), Some(cur)) => cand > cur,
        _ => false,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn verifies_rfc2104_hmac_and_origin() {
        // RFC 4231 Test Case 2
        let mac = hmac_sha256_hex(b"Jefe", b"what do ya want for nothing?");
        assert_eq!(
            mac,
            "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
        );
        assert!(validate_download_origin(
            "https://panel.example.com/api/v1/agent/releases/x/download",
            "https://panel.example.com"
        )
        .is_ok());
        assert!(validate_download_origin(
            "https://evil.example.com/api/v1/agent/releases/x/download",
            "https://panel.example.com"
        )
        .is_err());
        assert!(is_semver_newer("0.4.0", "0.3.1"));
        assert!(!is_semver_newer("0.3.1", "0.3.1"));
    }

    #[test]
    fn rejects_mismatched_smoke_output_and_size() {
        assert!(verify_smoke_version_output_for(
            "infoflow-compute-agent",
            "infoflow-compute-agent 0.3.2\n",
            "0.3.2"
        )
        .is_ok());
        assert!(verify_smoke_version_output_for(
            "infoflow-compute-agent",
            "infoflow-agent 0.3.2\n",
            "0.3.2"
        )
        .is_err());
        assert!(validate_expected_size(100, Some(200), DEFAULT_MAX_UPDATE_BYTES).is_err());
    }
}
