use std::net::{IpAddr, Ipv4Addr};
use std::sync::Arc;

use bambulab::camera::{AUTH_PACKET_LEN, FRAME_HEADER_LEN, Port6000CameraClient};
use bambulab::tls::install_ring_provider;
use printer_core::CameraClient;
use rcgen::generate_simple_self_signed;
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio_rustls::TlsAcceptor;

#[tokio::test]
async fn port_6000_tls_camera_sends_80b_auth_and_reads_frames() {
    install_ring_provider();
    let cert = generate_simple_self_signed(vec!["localhost".into()]).unwrap();
    let cert_der = CertificateDer::from(cert.cert.der().to_vec());
    let key_der = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(cert.key_pair.serialize_der()));
    #[allow(deprecated)]
    let server_cfg = rustls::ServerConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .unwrap()
    .with_no_client_auth()
    .with_single_cert(vec![cert_der], key_der)
    .unwrap();
    let acceptor = TlsAcceptor::from(Arc::new(server_cfg));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let mut tls = acceptor.accept(tcp).await.unwrap();

        let mut auth = [0u8; AUTH_PACKET_LEN];
        tls.read_exact(&mut auth).await.unwrap();
        assert_eq!(u32::from_le_bytes(auth[0..4].try_into().unwrap()), 0x40);
        assert_eq!(u32::from_le_bytes(auth[4..8].try_into().unwrap()), 0x3000);
        assert_eq!(&auth[16..20], b"bblp");
        assert_eq!(&auth[48..56], b"12345678");

        for jpeg in [&b"\xFF\xD8FRAME1\xFF\xD9"[..], &b"\xFF\xD8FRAME2!\xFF\xD9"[..]] {
            let mut hdr = [0u8; FRAME_HEADER_LEN];
            hdr[0..4].copy_from_slice(&(jpeg.len() as u32).to_le_bytes());
            tls.write_all(&hdr).await.unwrap();
            tls.write_all(jpeg).await.unwrap();
        }
        tls.flush().await.unwrap();
    });

    let mut cam = Port6000CameraClient::with_port(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "12345678");
    let f1 = cam.next_frame().await.unwrap();
    assert_eq!(f1.jpeg_bytes, b"\xFF\xD8FRAME1\xFF\xD9");
    let f2 = cam.next_frame().await.unwrap();
    assert_eq!(f2.jpeg_bytes, b"\xFF\xD8FRAME2!\xFF\xD9");
    server.await.unwrap();
}
