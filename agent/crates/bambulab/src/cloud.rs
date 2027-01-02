use printer_core::{PrintTaskRecord, PrinterError, Result};
use reqwest::header::{HeaderMap, HeaderName, HeaderValue, USER_AGENT};
use reqwest::Client;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::mqtt::BambuMqttConfig;

/// Default official Bambu Studio client identity headers (`BambuStudio.dll` 02.09.02.62, `0x2547b90`).
pub const DEFAULT_CLIENT_TYPE: &str = "slicer";
pub const DEFAULT_CLIENT_NAME: &str = "BambuStudio";
pub const DEFAULT_CLIENT_VERSION: &str = "02.09.02.62";
pub const DEFAULT_OS_TYPE: &str = "windows";
pub const DEFAULT_OS_VERSION: &str = "10.0.22631";
pub const DEFAULT_DEVICE_ID: &str = "00000000-0000-0000-0000-000000000000";
pub const DEFAULT_LANGUAGE: &str = "en-US";
pub const DEFAULT_USER_AGENT: &str = "BBL-Slicer/v02.09.02.62";

/// Build the default Bambu Lab cloud HTTP identity headers (all 7 `X-BBL-*` headers + `User-Agent`).
pub fn default_client_headers() -> HeaderMap {
    let mut headers = HeaderMap::new();
    headers.insert(USER_AGENT, HeaderValue::from_static(DEFAULT_USER_AGENT));
    headers.insert(
        HeaderName::from_static("x-bbl-client-type"),
        HeaderValue::from_static(DEFAULT_CLIENT_TYPE),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-client-name"),
        HeaderValue::from_static(DEFAULT_CLIENT_NAME),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-client-version"),
        HeaderValue::from_static(DEFAULT_CLIENT_VERSION),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-os-type"),
        HeaderValue::from_static(DEFAULT_OS_TYPE),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-os-version"),
        HeaderValue::from_static(DEFAULT_OS_VERSION),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-device-id"),
        HeaderValue::from_static(DEFAULT_DEVICE_ID),
    );
    headers.insert(
        HeaderName::from_static("x-bbl-language"),
        HeaderValue::from_static(DEFAULT_LANGUAGE),
    );
    headers
}

/// Bambu Lab cloud region endpoints.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum BambuRegion {
    Global,
    China,
}

impl BambuRegion {
    pub fn api_base(self) -> &'static str {
        match self {
            Self::Global => "https://api.bambulab.com",
            Self::China => "https://api.bambulab.cn",
        }
    }

    pub fn mqtt_broker(self) -> &'static str {
        match self {
            Self::Global => "us.mqtt.bambulab.com",
            Self::China => "cn.mqtt.bambulab.com",
        }
    }
}

/// Login response returned by `/v1/user-service/user/login`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LoginResponse {
    #[serde(default, rename = "accessToken")]
    pub access_token: Option<String>,
    #[serde(default, rename = "refreshToken")]
    pub refresh_token: Option<String>,
    #[serde(default, rename = "loginType")]
    pub login_type: Option<String>,
    #[serde(default)]
    pub success: Option<bool>,
}

/// Bound printer record returned by `/v1/iot-service/api/user/bind`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BoundDevice {
    pub dev_id: String,
    #[serde(default)]
    pub name: Option<String>,
    #[serde(default)]
    pub online: Option<bool>,
    #[serde(default)]
    pub dev_model_name: Option<String>,
    #[serde(default)]
    pub dev_access_code: Option<String>,
}

/// Allowed official Bambu Lab cloud API origins.
pub const ALLOWED_CLOUD_BASE_URLS: &[&str] = &[
    "https://api.bambulab.com",
    "https://api.bambulab.cn",
];

/// Validate a caller-supplied Bambu Lab cloud `base_url` against the strict official allowlist.
pub fn validate_cloud_base_url(raw: &str) -> Result<String> {
    let trimmed = raw.trim().trim_end_matches('/');
    let lower = trimmed.to_ascii_lowercase();
    for &allowed in ALLOWED_CLOUD_BASE_URLS {
        if lower == allowed {
            return Ok(allowed.to_string());
        }
    }
    Err(PrinterError::Protocol(format!(
        "disallowed Bambu cloud base_url: {raw}"
    )))
}

/// Client for Bambu Lab Cloud REST APIs using user-supplied account credentials.
#[derive(Clone)]
pub struct BambuCloudClient {
    region: BambuRegion,
    base_url: String,
    client: Client,
    access_token: Option<String>,
}

impl BambuCloudClient {
    pub fn new(region: BambuRegion) -> Self {
        let client = Client::builder()
            .default_headers(default_client_headers())
            .redirect(reqwest::redirect::Policy::none())
            .timeout(std::time::Duration::from_secs(30))
            .build()
            .expect("failed to build BambuCloudClient HTTP client");
        Self {
            region,
            base_url: region.api_base().to_string(),
            client,
            access_token: None,
        }
    }

    /// Override API base URL (useful for local mock testing or enterprise proxies).
    pub fn with_base_url(mut self, base_url: impl Into<String>) -> Self {
        self.base_url = base_url.into().trim_end_matches('/').to_string();
        self
    }

    pub fn with_token(mut self, token: impl Into<String>) -> Self {
        self.access_token = Some(token.into());
        self
    }

    pub async fn login(&mut self, account: &str, password: &str) -> Result<LoginResponse> {
        let url = format!("{}/v1/user-service/user/login", self.base_url);
        let resp = self
            .client
            .post(&url)
            .json(&json!({ "account": account, "password": password }))
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Auth(format!(
                "Bambu login failed: HTTP {}",
                resp.status()
            )));
        }
        let body: LoginResponse = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if let Some(tok) = &body.access_token {
            self.access_token = Some(tok.clone());
        }
        Ok(body)
    }

    pub async fn verify_code(&mut self, account: &str, code: &str) -> Result<LoginResponse> {
        let url = format!("{}/v1/user-service/user/login", self.base_url);
        let resp = self
            .client
            .post(&url)
            .json(&json!({ "account": account, "code": code }))
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Auth(format!(
                "Bambu 2FA verify failed: HTTP {}",
                resp.status()
            )));
        }
        let body: LoginResponse = resp
            .json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if let Some(tok) = &body.access_token {
            self.access_token = Some(tok.clone());
        }
        Ok(body)
    }

    async fn get_authed(&self, path: &str) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing Bambu access token".into()))?;
        let url = format!("{}{path}", self.base_url);
        let resp = self
            .client
            .get(&url)
            .bearer_auth(token)
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("GET {url}: HTTP {}", resp.status())));
        }
        resp.json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))
    }

    async fn post_authed(&self, path: &str, body: &Value) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing Bambu access token".into()))?;
        let url = format!("{}{path}", self.base_url);
        let resp = self
            .client
            .post(&url)
            .bearer_auth(token)
            .json(body)
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("POST {url}: HTTP {}", resp.status())));
        }
        resp.json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))
    }

    async fn put_authed(&self, path: &str, body: &Value) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing Bambu access token".into()))?;
        let url = format!("{}{path}", self.base_url);
        let resp = self
            .client
            .put(&url)
            .bearer_auth(token)
            .json(body)
            .send()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!("PUT {url}: HTTP {}", resp.status())));
        }
        resp.json()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))
    }

    /// Bind/add a printer to the Bambu account using the PIN code displayed on its screen
    /// (`POST /v1/iot-service/api/user/bind`).
    pub async fn bind_device_with_pin(
        &self,
        device_id: &str,
        device_name: &str,
        bind_code: &str,
    ) -> Result<Value> {
        self.post_authed(
            "/v1/iot-service/api/user/bind",
            &json!({
                "device_id": device_id,
                "device_name": device_name,
                "bind_code": bind_code
            }),
        )
        .await
    }

    /// Unbind a printer from the Bambu account (`DELETE /v1/iot-service/api/user/bind?dev_id=...`).
    pub async fn unbind_device(&self, dev_id: &str) -> Result<Value> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing Bambu access token".into()))?;
        let url = format!("{}/v1/iot-service/api/user/bind", self.base_url);
        let resp = self
            .client
            .delete(&url)
            .bearer_auth(token)
            .query(&[("dev_id", dev_id)])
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

    /// Rename a cloud-bound printer (`PUT /v1/iot-service/api/user/device/info`).
    pub async fn rename_device(&self, dev_id: &str, new_name: &str) -> Result<Value> {
        self.put_authed(
            "/v1/iot-service/api/user/device/info",
            &json!({ "dev_id": dev_id, "name": new_name }),
        )
        .await
    }

    /// Request a time-limited camera/streaming token (`POST /v1/iot-service/api/user/ttcode`).
    pub async fn get_ttcode(&self, dev_id: &str) -> Result<Value> {
        self.post_authed(
            "/v1/iot-service/api/user/ttcode",
            &json!({ "dev_id": dev_id }),
        )
        .await
    }

    /// Fetch print task history (`GET /v1/user-service/my/tasks?limit=...`).
    pub async fn list_tasks(&self, limit: u32) -> Result<Vec<PrintTaskRecord>> {
        let val = self
            .get_authed(&format!("/v1/user-service/my/tasks?limit={limit}"))
            .await?;
        let hits = val
            .get("hits")
            .or_else(|| val.get("tasks"))
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default();
        Ok(hits
            .into_iter()
            .map(|h| PrintTaskRecord {
                task_id: h
                    .get("id")
                    .map(|v| {
                        v.as_str()
                            .map(String::from)
                            .unwrap_or_else(|| v.to_string())
                    })
                    .unwrap_or_default(),
                title: h.get("title").and_then(Value::as_str).map(String::from),
                device_id: h
                    .get("deviceId")
                    .or_else(|| h.get("dev_id"))
                    .and_then(Value::as_str)
                    .map(String::from),
                status: h.get("status").map(|v| {
                    v.as_str()
                        .map(String::from)
                        .unwrap_or_else(|| v.to_string())
                }),
                cover_url: h.get("cover").and_then(Value::as_str).map(String::from),
                cost_time_secs: h.get("costTime").and_then(Value::as_u64),
                weight_grams: h.get("weight").and_then(Value::as_f64).map(|f| f as f32),
                start_time: h.get("startTime").and_then(Value::as_str).map(String::from),
            })
            .collect())
    }

    /// List cloud projects (`GET /v1/iot-service/api/user/project`).
    pub async fn list_projects(&self) -> Result<Value> {
        self.get_authed("/v1/iot-service/api/user/project").await
    }

    /// Create a cloud project (`POST /v1/iot-service/api/user/project`).
    pub async fn create_project(&self, body: &Value) -> Result<Value> {
        self.post_authed("/v1/iot-service/api/user/project", body)
            .await
    }

    /// Fetch user slicer settings (`GET /v1/iot-service/api/slicer/setting`).
    pub async fn get_slicer_settings(&self) -> Result<Value> {
        self.get_authed("/v1/iot-service/api/slicer/setting").await
    }

    /// Fetch user preferences and extract numeric/string `uid` for Cloud MQTT (`u_{uid}`).
    pub async fn get_user_uid(&self) -> Result<String> {
        let val = self
            .get_authed("/v1/design-user-service/my/preference")
            .await?;
        val.get("uid")
            .and_then(|v| {
                v.as_u64()
                    .map(|n| n.to_string())
                    .or_else(|| v.as_str().map(String::from))
            })
            .ok_or_else(|| PrinterError::Protocol("missing uid in user preference".into()))
    }

    pub async fn get_bound_devices(&self) -> Result<Vec<BoundDevice>> {
        let val = self.get_authed("/v1/iot-service/api/user/bind").await?;
        let devices = val
            .get("devices")
            .cloned()
            .unwrap_or_else(|| Value::Array(Vec::new()));
        serde_json::from_value(devices).map_err(PrinterError::Serialization)
    }

    pub async fn get_device_versions(&self) -> Result<Value> {
        self.get_authed("/v1/iot-service/api/user/device/version")
            .await
    }

    /// Construct a Cloud MQTT configuration using this client's access token.
    pub fn cloud_mqtt_config(&self, user_id: impl Into<String>, serial: impl Into<String>) -> Result<BambuMqttConfig> {
        let token = self
            .access_token
            .as_deref()
            .ok_or_else(|| PrinterError::Auth("missing Bambu access token".into()))?;
        Ok(BambuMqttConfig::cloud(
            self.region.mqtt_broker(),
            serial,
            user_id,
            token,
        ))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_allowed_bambu_cloud_base_urls() {
        assert_eq!(
            validate_cloud_base_url("https://api.bambulab.com/").unwrap(),
            "https://api.bambulab.com"
        );
        assert_eq!(
            validate_cloud_base_url("https://api.bambulab.cn").unwrap(),
            "https://api.bambulab.cn"
        );
        for bad in [
            "http://api.bambulab.com",
            "http://127.0.0.1:8080",
            "http://169.254.169.254/latest/meta-data",
            "https://api.bambulab.com@evil.example",
            "https://api.bambulab.com/v1",
            "https://api.fdmcloud.flashforge.com",
        ] {
            assert!(validate_cloud_base_url(bad).is_err(), "expected reject for {bad}");
        }
    }
}
