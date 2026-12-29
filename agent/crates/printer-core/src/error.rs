use thiserror::Error;

/// Unified error type returned by all printer protocol crates.
#[derive(Debug, Error)]
pub enum PrinterError {
    #[error("connection failed: {0}")]
    Connection(String),

    #[error("authentication failed: {0}")]
    Auth(String),

    #[error("protocol error: {0}")]
    Protocol(String),

    #[error("request timed out: {0}")]
    Timeout(String),

    #[error("I/O error: {0}")]
    Io(#[from] std::io::Error),

    #[error("serialization error: {0}")]
    Serialization(#[from] serde_json::Error),

    #[error("unsupported operation: {0}")]
    Unsupported(String),

    #[error("command rejected by printer: {0}")]
    Rejected(String),

    #[error("TLS error: {0}")]
    Tls(String),

    #[error("HTTP error: {0}")]
    Http(String),

    #[error("MQTT error: {0}")]
    Mqtt(String),

    #[error("FTPS error: {0}")]
    Ftp(String),
}

pub type Result<T> = std::result::Result<T, PrinterError>;
