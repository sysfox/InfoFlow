package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("s3cr3t-passphrase")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("expected argon2id hash prefix, got %q", hash)
	}
	if !VerifyPassword(hash, "s3cr3t-passphrase") {
		t.Fatal("expected password verification to succeed")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("expected password verification to fail for wrong password")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error for short password")
	}
}

func TestGenerateOpaqueToken(t *testing.T) {
	raw1, hash1, err := GenerateOpaqueToken(PATPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken: %v", err)
	}
	raw2, hash2, err := GenerateOpaqueToken(PATPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken 2: %v", err)
	}
	if !strings.HasPrefix(raw1, PATPrefix) {
		t.Fatalf("expected prefix %q, got %q", PATPrefix, raw1)
	}
	if raw1 == raw2 || hash1 == hash2 {
		t.Fatal("expected unique tokens")
	}
	if HashToken(raw1) != hash1 {
		t.Fatal("HashToken mismatch")
	}
}
