use std::sync::Arc;

use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::client::ClientSessionMemoryCache;
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{ClientConfig, DigitallySignedStruct, RootCertStore, SignatureScheme};

/// Ensure the `ring` crypto provider is installed as the process default (idempotent).
#[allow(deprecated)]
pub fn install_ring_provider() {
    let _ = rustls::crypto::ring::default_provider().install_default();
}

/// Verifier used **exclusively** for local LAN connections to Bambu Lab printers,
/// which present self-signed certificates on ports 8883 (MQTTS), 990 (FTPS), and 6000 (Camera).
#[derive(Debug)]
struct LanNoVerifier;

impl ServerCertVerifier for LanNoVerifier {
    fn verify_server_cert(
        &self,
        _end_entity: &CertificateDer<'_>,
        _intermediates: &[CertificateDer<'_>],
        _server_name: &ServerName<'_>,
        _ocsp_response: &[u8],
        _now: UnixTime,
    ) -> std::result::Result<ServerCertVerified, rustls::Error> {
        Ok(ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn verify_tls13_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    #[allow(deprecated)]
    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        rustls::crypto::ring::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
    }
}

/// Build a LAN `rustls::ClientConfig` accepting self-signed printer certificates
/// and enabling TLS session caching (required for Bambu FTPS port 990 data-channel resumption).
#[allow(deprecated)]
pub fn insecure_lan_tls_config() -> Arc<ClientConfig> {
    install_ring_provider();
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let mut cfg = ClientConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .expect("default TLS protocol versions")
        .dangerous()
        .with_custom_certificate_verifier(Arc::new(LanNoVerifier))
        .with_no_client_auth();
    // Critical for Bambu Lab FTPS: control and passive data sockets must resume the same TLS session.
    cfg.resumption = rustls::client::Resumption::store(Arc::new(ClientSessionMemoryCache::new(64)));
    Arc::new(cfg)
}

/// Build a standard root-verified `rustls::ClientConfig` for Bambu Cloud MQTT brokers.
#[allow(deprecated)]
pub fn cloud_tls_config() -> Arc<ClientConfig> {
    install_ring_provider();
    let mut root_store = RootCertStore::empty();
    root_store.extend(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let cfg = ClientConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .expect("default TLS protocol versions")
        .with_root_certificates(root_store)
        .with_no_client_auth();
    Arc::new(cfg)
}
