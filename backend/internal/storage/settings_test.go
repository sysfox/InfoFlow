package storage

import (
	"strings"
	"testing"
)

func TestEncryptDecryptAndMaskSecret(t *testing.T) {
	const signingSecret = "prod-signing-secret-xyz"
	const plaintext = "AKIDsupersecret123456"

	enc, err := EncryptSecret(signingSecret, plaintext)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	if !strings.HasPrefix(enc, "v1:") {
		t.Fatalf("expected v1: prefix, got %q", enc)
	}
	if strings.Contains(enc, plaintext) {
		t.Fatalf("ciphertext must not contain plaintext")
	}

	got, err := DecryptSecret(signingSecret, enc)
	if err != nil {
		t.Fatalf("DecryptSecret: %v", err)
	}
	if got != plaintext {
		t.Fatalf("DecryptSecret = %q, want %q", got, plaintext)
	}

	if _, err := DecryptSecret("wrong-secret", enc); err == nil {
		t.Fatal("expected decryption failure with wrong signing secret")
	}

	if MaskSecret("") != "" {
		t.Fatalf("expected empty mask for empty string")
	}
	if MaskSecret("ab") != "****" {
		t.Fatalf("expected **** for short secret")
	}
	if MaskSecret("12345678") != "****5678" {
		t.Fatalf("unexpected mask: %q", MaskSecret("12345678"))
	}
}

func TestValidateEndpointSSRF(t *testing.T) {
	blocked := []string{
		"http://cos.ap-guangzhou.myqcloud.com",
		"ftp://cos.ap-guangzhou.myqcloud.com",
		"https://127.0.0.1:9000",
		"https://10.0.0.5:9000",
		"https://172.16.0.1",
		"https://192.168.1.10",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]:9000",
		"https://localhost:9000",
		"https://user:pass@1.1.1.1",
		"https://1.1.1.1?foo=bar",
		"https://1.1.1.1#frag",
		"https://minio.internal",
	}
	for _, raw := range blocked {
		if _, err := ValidateEndpoint(raw, false); err == nil {
			t.Errorf("ValidateEndpoint(%q, allowPrivate=false) expected SSRF/scheme error, got nil", raw)
		}
	}

	// Public literal IP over https should pass.
	if got, err := ValidateEndpoint("https://1.1.1.1/", false); err != nil || got != "https://1.1.1.1" {
		t.Errorf("ValidateEndpoint(public https) = (%q, %v), want (https://1.1.1.1, nil)", got, err)
	}

	// Private HTTP MinIO allowed when allowPrivate=true.
	if got, err := ValidateEndpoint("http://127.0.0.1:9000/", true); err != nil || got != "http://127.0.0.1:9000" {
		t.Errorf("ValidateEndpoint(private http, allowPrivate=true) = (%q, %v)", got, err)
	}

	// Invalid scheme still rejected even when allowPrivate=true.
	if _, err := ValidateEndpoint("file:///etc/passwd", true); err == nil {
		t.Error("expected file:// rejected even when allowPrivate=true")
	}
}

func TestValidateStoredSettingsRejectsNoneMode(t *testing.T) {
	s := DefaultStoredSettings()
	s.CDNAuthMode = "none"
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected cdn_auth_mode='none' to be rejected")
	}

	s = DefaultStoredSettings()
	s.Enabled = true
	s.Region = "ap-guangzhou"
	s.Bucket = "demo-123"
	s.CDNAuthMode = CDNAuthModeEdgeOneTypeA
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected missing cdn_base_url/cdn_auth_key to fail for edgeone_type_a")
	}

	s.CDNBaseURL = "https://1.1.1.1"
	if err := validateStoredSettings(&s, "ak", "sk", "edgekey", false); err != nil {
		t.Fatalf("expected valid settings to pass: %v", err)
	}
}
