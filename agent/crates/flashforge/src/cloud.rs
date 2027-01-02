use printer_core::{PrinterError, Result, TimelapseEntry};
use reqwest::header::{HeaderMap, HeaderName, HeaderValue, ACCEPT, ACCEPT_LANGUAGE, USER_AGENT};
use reqwest::Client;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

/// Base URL for FlashForge FDM cloud API (verified from `FlashNetwork.dll`).
pub const FDM_CLOUD_BASE: &str = "https://api.fdmcloud.flashforge.com";
/// Allowed official FlashForge cloud API origins.
pub const ALLOWED_CLOUD_BASE_URLS: &[&str] = &[FDM_CLOUD_BASE];

/// Validate a caller-supplied FlashForge cloud `base_url` against the strict official allowlist.
pub fn validate_cloud_base_url(raw: &str) -> Result<String> {
    let trimmed = raw.trim().trim_end_matches('/');
    let lower = trimmed.to_ascii_lowercase();
    for &allowed in ALLOWED_CLOUD_BASE_URLS {
        if lower == allowed {
            return Ok(allowed.to_string());
        }
    }
    Err(PrinterError::Protocol(format!(
        "disallowed FlashForge cloud base_url: {raw}"
    )))
}
/// Base URL for Flash3DCloud API.
pub const FLASH3D_CLOUD_BASE: &str = "https://api.flash3dcloud.com";
/// Base URL for VoxelShare global API.
pub const VOXELSHARE_GLOBAL_BASE: &str = "https://api.voxelshare.com";
/// Base URL for VoxelShare China API.
pub const VOXELSHARE_CN_BASE: &str = "https://api.voxelshare.cn";

/// OAuth token response returned by `/oauth/token`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OAuthToken {
    pub access_token: String,
    #[serde(default)]
    pub refresh_token: Option<String>,
    #[serde(default)]
    pub expires_in: Option<u64>,
    #[serde(default)]
    pub token_type: Option<String>,
}

/// MQTT broker configuration returned by `/api/v2/external/truck/device/mqtt/config`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CloudMqttConfig {
    pub server: String,
    #[serde(default)]
    pub password: Option<String>,
    #[serde(default, rename = "uTopic")]
    pub u_topic: Option<String>,
    #[serde(default, rename = "commonTopics")]
    pub common_topics: Vec<String>,
}

/// Default `User-Agent` matching `FlashNetwork.dll` (`0x2ef960`).
pub const CLOUD_USER_AGENT: &str = "FlashNetwork/3.5.0";
/// Default `Accept-Language` header matching `FlashNetwork.dll`.
pub const CLOUD_ACCEPT_LANGUAGE: &str = "en-US";
/// Default `clientType` header matching `FlashNetwork.dll` (`0x2f0244`).
pub const CLOUD_CLIENT_TYPE: &str = "pc";

/// Lightweight client for FlashForge Cloud REST endpoints using user-supplied credentials.
#[derive(Clone)]
pub struct FlashForgeCloudClient {
    base_url: String,
    client: Client,
    access_token: Option<String>,
    client_id: Option<String>,
}

impl FlashForgeCloudClient {
    pub fn new(base_url: impl Into<String>) -> Self {
        let mut headers = HeaderMap::new();
        headers.insert(USER_AGENT, HeaderValue::from_static(CLOUD_USER_AGENT));
        headers.insert(ACCEPT, HeaderValue::from_static("application/json"));
        headers.insert(
            ACCEPT_LANGUAGE,
            HeaderValue::from_static(CLOUD_ACCEPT_LANGUAGE),
        );
        headers.insert(
            HeaderName::from_static("clienttype"),
            HeaderValue::from_static(CLOUD_CLIENT_TYPE),
        );
        let client = Client::builder()
            .default_headers(headers)
            .redirect(reqwest::redirect::Policy::none())
            .timeout(std::time::Duration::from_secs(30))
            .build()
            .expect("failed to build FlashForgeCloudClient HTTP client");
        Self {
            base_url: base_url.into().trim_end_matches('/').to_string(),
            client,
            access_token: None,
            client_id: None,
        }
    }

    pub fn with_token(mut self, token: impl Into<String>) -> Self {
        self.access_token = Some(token.into());
        self
    }

    /// Attach `clientId` header on authenticated cloud requests (matches `FlashNetwork.dll`).
    pub fn with_client_id(mut self, client_id: impl Into<String>) -> Self {
        self.client_id = Some(client_id.into());
        self
    }

    pub async fn oauth_password_login(
        &mut self,
        client_id: &str,
        username: &str,
        password: &str,
    ) -> Result<OAuthToken> {
        let url = format!("{}/oauth/token", self.base_url);
        let resp = self
            .client
            .post(&url)
            .query(&[
                ("grant_type", "password"),
                ("scope", "*"),
                ("password_type", "password"),
                ("client_id", client_id),
                ("username", username),
                ("password", password),
            ])
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Auth(format!(
                "OAuth login failed: HTTP {}",
                resp.status()
            )));
        }
        let token: OAuthToken = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        self.access_token = Some(token.access_token.clone());
        Ok(token)
    }

    async fn get_authed(&self, path: &str) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing cloud access token".into()))?;
        let url = format!("{}{path}", self.base_url);
        let mut req = self.client.get(&url).bearer_auth(token);
        if let Some(cid) = &self.client_id {
            req = req.header("clientId", cid);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("GET {url}: HTTP {}", resp.status())));
        }
        let val: Value = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        check_cloud_json_code(&format!("GET {path}"), &val)?;
        Ok(val)
    }

    /// List cloud-bound devices using `FlashNetwork.dll` default paging query params
    /// (`currentPage=1&pageSize=100&appId=0&platform=0`).
    pub async fn list_devices(&self) -> Result<Value> {
        self.list_devices_paged(1, 100, 0, 0).await
    }

    pub async fn device_details(&self) -> Result<Value> {
        self.get_authed("/api/v2/external/truck/device/details").await
    }

    pub async fn mqtt_config(&self) -> Result<CloudMqttConfig> {
        let val = self
            .get_authed("/api/v2/external/truck/device/mqtt/config")
            .await?;
        let data = val.get("data").cloned().unwrap_or(val);
        serde_json::from_value(data).map_err(PrinterError::Serialization)
    }

    pub async fn create_command(&self, body: &Value) -> Result<Value> {
        self.post_authed("/api/v2/external/truck/cmd/create", body)
            .await
    }

    async fn post_authed(&self, path: &str, body: &Value) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing cloud access token".into()))?;
        let url = format!("{}{path}", self.base_url);
        // Note: reqwest/hyper lowercases header names and adds OWS (`content-type: application/json`)
        // over HTTPS TLS; FlashNetwork.dll sends `Content-Type:application/json`.
        let mut req = self
            .client
            .post(&url)
            .bearer_auth(token)
            .header("content-type", "application/json")
            .json(body);
        if let Some(cid) = &self.client_id {
            req = req.header("clientId", cid);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("POST {url}: HTTP {}", resp.status())));
        }
        let val: Value = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        check_cloud_json_code(&format!("POST {path}"), &val)?;
        Ok(val)
    }

    /// Send an SMS/email verification captcha (`POST /user/sendMobileCaptcha`).
    pub async fn send_mobile_captcha(&self, account: &str) -> Result<Value> {
        let url = format!("{}/user/sendMobileCaptcha", self.base_url);
        let resp = self
            .client
            .post(&url)
            .json(&json!({ "account": account }))
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("POST {url}: HTTP {}", resp.status())));
        }
        let val: Value = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        check_cloud_json_code("POST /user/sendMobileCaptcha", &val)?;
        Ok(val)
    }

    /// OAuth login using verification captcha (`password_type=captcha`).
    pub async fn oauth_captcha_login(
        &mut self,
        client_id: &str,
        username: &str,
        captcha: &str,
    ) -> Result<OAuthToken> {
        let url = format!("{}/oauth/token", self.base_url);
        let resp = self
            .client
            .post(&url)
            .query(&[
                ("grant_type", "password"),
                ("scope", "*"),
                ("password_type", "captcha"),
                ("client_id", client_id),
                ("username", username),
                ("password", captcha),
            ])
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Auth(format!(
                "OAuth captcha login failed: HTTP {}",
                resp.status()
            )));
        }
        let token: OAuthToken = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        self.access_token = Some(token.access_token.clone());
        Ok(token)
    }

    /// Refresh an OAuth access token (`grant_type=refresh_token`).
    pub async fn oauth_refresh_token(
        &mut self,
        client_id: &str,
        refresh_token: &str,
    ) -> Result<OAuthToken> {
        let url = format!("{}/oauth/token", self.base_url);
        let resp = self
            .client
            .post(&url)
            .query(&[
                ("grant_type", "refresh_token"),
                ("client_id", client_id),
                ("refresh_token", refresh_token),
            ])
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Auth(format!(
                "OAuth refresh failed: HTTP {}",
                resp.status()
            )));
        }
        let token: OAuthToken = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        self.access_token = Some(token.access_token.clone());
        Ok(token)
    }

    /// Bind/add a printer to the cloud account using its `serialNumber` and `checkCode`
    /// (`POST /api/v2/external/truck/device/create`).
    pub async fn bind_device(
        &self,
        serial_number: &str,
        check_code: &str,
        device_name: &str,
    ) -> Result<Value> {
        self.post_authed(
            "/api/v2/external/truck/device/create",
            &json!({
                "serialNumber": serial_number,
                "checkCode": check_code,
                "deviceName": device_name
            }),
        )
        .await
    }

    /// Unbind/delete a printer from the cloud account (`DELETE /api/v2/external/truck/device/delete`).
    pub async fn unbind_device(&self, device_id: &str) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing cloud access token".into()))?;
        let url = format!("{}/api/v2/external/truck/device/delete", self.base_url);
        let resp = self
            .client
            .delete(&url)
            .bearer_auth(token)
            .query(&[("id", device_id)])
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("DELETE {url}: HTTP {}", resp.status())));
        }
        resp.json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))
    }

    /// Paged cloud device list matching `FlashNetwork.dll` query params.
    pub async fn list_devices_paged(
        &self,
        current_page: u32,
        page_size: u32,
        app_id: i64,
        platform: i64,
    ) -> Result<Value> {
        let path = format!(
            "/api/v2/external/truck/device/list?currentPage={current_page}&pageSize={page_size}&appId={app_id}&platform={platform}"
        );
        self.get_authed(&path).await
    }

    /// Fetch details for a specific bound device (`GET /api/v2/external/truck/device/details?id=...`).
    pub async fn device_details_by_id(&self, device_id: &str) -> Result<Value> {
        let encoded = encode_query_param(device_id);
        let path = format!("/api/v2/external/truck/device/details?id={encoded}");
        self.get_authed(&path).await
    }

    /// List local files stored on a cloud-bound printer.
    pub async fn list_local_files(&self, device_id: &str) -> Result<Value> {
        let encoded = encode_query_param(device_id);
        let path = format!("/api/v2/external/truck/device/local_files?id={encoded}");
        self.get_authed(&path).await
    }

    /// Trigger a local job on a cloud-bound printer (`POST /api/v2/external/truck/device/localJob`).
    pub async fn start_local_job(&self, body: &Value) -> Result<Value> {
        self.post_authed("/api/v2/external/truck/device/localJob", body)
            .await
    }

    /// List timelapse videos for a cloud-bound device.
    pub async fn list_timelapse_videos(
        &self,
        device_id: &str,
        page_size: u32,
    ) -> Result<Vec<TimelapseEntry>> {
        let encoded = encode_query_param(device_id);
        let path = format!(
            "/api/v2/external/truck/device/delay_video/list?id={encoded}&currentPage=1&pageSize={page_size}"
        );
        let val = self.get_authed(&path).await?;
        let arr = val
            .get("data")
            .and_then(|d| d.get("videos").or_else(|| d.get("items")))
            .or_else(|| val.get("videos"))
            .or_else(|| val.get("items"))
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default();
        Ok(arr
            .into_iter()
            .map(|v| TimelapseEntry {
                name: v
                    .get("file_name")
                    .or_else(|| v.get("fileName"))
                    .or_else(|| v.get("name"))
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                path: None,
                size_bytes: v.get("size").and_then(Value::as_u64),
                url: v
                    .get("videoUrl")
                    .or_else(|| v.get("url"))
                    .and_then(Value::as_str)
                    .map(String::from),
                thumbnail_url: v
                    .get("thumbnail")
                    .and_then(Value::as_str)
                    .map(String::from),
                created_at: v
                    .get("createdAt")
                    .and_then(Value::as_str)
                    .map(String::from),
            })
            .collect())
    }

    /// Batch operate on timelapse videos (`POST /api/v2/external/truck/device/batch/delay_video`).
    pub async fn batch_timelapse(&self, body: &Value) -> Result<Value> {
        self.post_authed("/api/v2/external/truck/device/batch/delay_video", body)
            .await
    }

    /// Get presigned cloud upload configuration (`GET /api/v2/external/truck/device/upload/config`).
    pub async fn get_upload_config(&self) -> Result<Value> {
        self.get_authed("/api/v2/external/truck/device/upload/config")
            .await
    }

    /// Upload a zipped sliced archive to a presigned cloud URL.
    pub async fn upload_to_cloud_url(&self, upload_url: &str, zip_bytes: Vec<u8>) -> Result<()> {
        let resp = self
            .client
            .put(upload_url)
            .header("content-type", "application/zip")
            .header("cache-control", "no-cache")
            .body(zip_bytes)
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!(
                "PUT cloud upload failed: HTTP {}",
                resp.status()
            )));
        }
        Ok(())
    }

    /// Submit a cloud print/slicer job (`POST /api/v2/external/truck/slicer/cloud_job`).
    pub async fn create_cloud_slicer_job(&self, body: &Value) -> Result<Value> {
        self.post_authed("/api/v2/external/truck/slicer/cloud_job", body)
            .await
    }

    /// List cloud print history (`GET /api/v3/model/print`).
    pub async fn list_print_history(&self) -> Result<Value> {
        self.get_authed("/api/v3/model/print").await
    }

    /// Check desktop/app software updates (`GET /api/v3/message/getSoftUpdateMsg`).
    pub async fn check_software_update(&self) -> Result<Value> {
        self.get_authed("/api/v3/message/getSoftUpdateMsg").await
    }
}

fn encode_query_param(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

fn check_cloud_json_code(op: &str, val: &Value) -> Result<()> {
    match val.get("code") {
        None => Ok(()),
        Some(Value::Number(n)) => match n.as_i64() {
            Some(0) | Some(200) => Ok(()),
            Some(code) => Err(PrinterError::Rejected(format!(
                "{op} code {code}: {:?}",
                val.get("message")
            ))),
            None => Err(PrinterError::Protocol(format!(
                "{op} returned non-integer code: {n}"
            ))),
        },
        Some(Value::String(s)) => {
            let trimmed = s.trim();
            if trimmed == "0" || trimmed == "200" {
                Ok(())
            } else {
                Err(PrinterError::Rejected(format!(
                    "{op} code '{trimmed}': {:?}",
                    val.get("message")
                )))
            }
        }
        Some(other) => Err(PrinterError::Protocol(format!(
            "{op} returned invalid code field: {other}"
        ))),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_allowed_flashforge_cloud_base_urls() {
        assert_eq!(
            validate_cloud_base_url("https://api.fdmcloud.flashforge.com/").unwrap(),
            "https://api.fdmcloud.flashforge.com"
        );
        for bad in [
            "http://api.fdmcloud.flashforge.com",
            "http://127.0.0.1:8080",
            "http://169.254.169.254/latest/meta-data",
            "https://api.bambulab.com",
            "https://api.fdmcloud.flashforge.com/api",
        ] {
            assert!(validate_cloud_base_url(bad).is_err(), "expected reject for {bad}");
        }
    }

    #[test]
    fn encodes_query_params_and_checks_cloud_json_code() {
        assert_eq!(encode_query_param("dev-1&admin=1#x"), "dev-1%26admin%3D1%23x");
        assert!(check_cloud_json_code("GET /x", &json!({"code": 0})).is_ok());
        assert!(check_cloud_json_code("GET /x", &json!({"code": 200})).is_ok());
        assert!(check_cloud_json_code("GET /x", &json!({})).is_ok());
        assert!(matches!(
            check_cloud_json_code("GET /x", &json!({"code": 401, "message": "unauth"})),
            Err(PrinterError::Rejected(_))
        ));
        assert!(matches!(
            check_cloud_json_code("GET /x", &json!({"code": "500", "message": "err"})),
            Err(PrinterError::Rejected(_))
        ));
    }
}
