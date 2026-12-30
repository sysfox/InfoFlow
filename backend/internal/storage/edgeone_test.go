package storage

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testMD5(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestEncodePathSegments(t *testing.T) {
	in := "compute/outputs/ws/2026/12/job/中文 目录/a+b (1).txt"
	got := EncodePathSegments(in)
	if !strings.Contains(got, "/") {
		t.Fatalf("expected '/' separators preserved, got %q", got)
	}
	if strings.Contains(got, " ") || strings.Contains(got, "+") {
		t.Fatalf("expected spaces and '+' encoded as %%20/%%2B, got %q", got)
	}
	if !strings.Contains(got, "%20") || !strings.Contains(got, "%2B") {
		t.Fatalf("missing expected percent encoding in %q", got)
	}
	if !strings.Contains(got, "%E4%B8%AD%E6%96%87") {
		t.Fatalf("expected UTF-8 percent encoding for Chinese chars, got %q", got)
	}
	if strings.HasPrefix(got, "/") {
		t.Fatalf("expected no leading '/', got %q", got)
	}
}

func TestEdgeOneTypeASignatureVector(t *testing.T) {
	signer, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com/",
		AuthMode:             CDNAuthModeEdgeOneTypeA,
		AuthKey:              "secretkey",
		AuthParam:            "sign",
		DefaultTTL:           10 * time.Minute,
		AllowPrivateEndpoint: true,
	})
	if err != nil {
		t.Fatalf("NewEdgeOneSigner: %v", err)
	}

	exp := time.Unix(1700000000, 0).UTC()
	key := "attachments/images/11111111-1111-1111-1111-111111111111/2026/12/报告 1.png"
	signedURL, err := signer.signDeterministic(key, exp, "abcdef01", "0", PresignOptions{})
	if err != nil {
		t.Fatalf("signDeterministic: %v", err)
	}

	encodedKey := EncodePathSegments(key)
	wantHash := testMD5(fmt.Sprintf("/%s-%d-%s-%s-%s", encodedKey, exp.Unix(), "abcdef01", "0", "secretkey"))
	wantToken := fmt.Sprintf("%d-%s-%s-%s", exp.Unix(), "abcdef01", "0", wantHash)

	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if u.EscapedPath() != "/"+encodedKey {
		t.Fatalf("path = %q, want %q", u.EscapedPath(), "/"+encodedKey)
	}
	if got := u.Query().Get("sign"); got != wantToken {
		t.Fatalf("sign = %q, want %q", got, wantToken)
	}
}

func TestEdgeOneTypeDSignatureVector(t *testing.T) {
	signer, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com",
		AuthMode:             CDNAuthModeEdgeOneTypeD,
		AuthKey:              "typeDkey",
		AuthParam:            "sign",
		TsParam:              "t",
		DefaultTTL:           5 * time.Minute,
		AllowPrivateEndpoint: true,
	})
	if err != nil {
		t.Fatalf("NewEdgeOneSigner: %v", err)
	}

	exp := time.Unix(1700000600, 0).UTC()
	key := "compute/outputs/ws/2026/12/job/中文.csv"
	signedURL, err := signer.signDeterministic(key, exp, "unused", "0", PresignOptions{
		ContentDisposition: `attachment; filename="report.csv"`,
	})
	if err != nil {
		t.Fatalf("signDeterministic: %v", err)
	}

	encodedKey := EncodePathSegments(key)
	tsHex := strconv.FormatInt(exp.Unix(), 16)
	wantHash := testMD5("typeDkey/" + encodedKey + tsHex)

	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if got := u.Query().Get("sign"); got != wantHash {
		t.Fatalf("sign = %q, want %q", got, wantHash)
	}
	if got := u.Query().Get("t"); got != tsHex {
		t.Fatalf("t = %q, want %q", got, tsHex)
	}
	if got := u.Query().Get("response-content-disposition"); got != `attachment; filename="report.csv"` {
		t.Fatalf("response-content-disposition = %q", got)
	}
}

func TestEdgeOneTypeDDecimalTimeFormatAndSignURLUsesNow(t *testing.T) {
	fixedNow := time.Unix(1700001234, 0).UTC()
	signer, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com",
		AuthMode:             CDNAuthModeEdgeOneTypeD,
		AuthKey:              "typeDkey",
		AuthParam:            "sign",
		TsParam:              "t",
		TimeFormat:           "dec",
		DefaultTTL:           10 * time.Minute,
		AllowPrivateEndpoint: true,
	})
	if err != nil {
		t.Fatalf("NewEdgeOneSigner: %v", err)
	}
	signer.nowFunc = func() time.Time { return fixedNow }

	key := "attachments/docs/ws/2026/12/a.pdf"
	signedURL, expiresAt, err := signer.SignURL(key, PresignOptions{})
	if err != nil {
		t.Fatalf("SignURL: %v", err)
	}
	if !expiresAt.Equal(fixedNow.Add(10 * time.Minute)) {
		t.Fatalf("expiresAt = %v, want %v", expiresAt, fixedNow.Add(10*time.Minute))
	}

	tsDec := strconv.FormatInt(fixedNow.Unix(), 10)
	wantHash := testMD5("typeDkey/" + EncodePathSegments(key) + tsDec)

	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if got := u.Query().Get("t"); got != tsDec {
		t.Fatalf("t = %q, want generation timestamp %q (not expiresAt)", got, tsDec)
	}
	if got := u.Query().Get("sign"); got != wantHash {
		t.Fatalf("sign = %q, want %q", got, wantHash)
	}

	// Type A also signs now.Unix(), not now+ttl.
	signerA, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com",
		AuthMode:             CDNAuthModeEdgeOneTypeA,
		AuthKey:              "typeAkey",
		DefaultTTL:           10 * time.Minute,
		AllowPrivateEndpoint: true,
	})
	if err != nil {
		t.Fatalf("NewEdgeOneSigner Type A: %v", err)
	}
	signerA.nowFunc = func() time.Time { return fixedNow }
	signedA, expiresA, err := signerA.SignURL(key, PresignOptions{})
	if err != nil {
		t.Fatalf("SignURL Type A: %v", err)
	}
	if !expiresA.Equal(fixedNow.Add(10 * time.Minute)) {
		t.Fatalf("Type A expiresAt = %v, want %v", expiresA, fixedNow.Add(10*time.Minute))
	}
	uA, err := url.Parse(signedA)
	if err != nil {
		t.Fatalf("url.Parse Type A: %v", err)
	}
	if !strings.HasPrefix(uA.Query().Get("sign"), strconv.FormatInt(fixedNow.Unix(), 10)+"-") {
		t.Fatalf("Type A sign token must start with generation timestamp %d, got %q", fixedNow.Unix(), uA.Query().Get("sign"))
	}
}

func TestEdgeOneRejectsInvalidAuthMode(t *testing.T) {
	if _, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com",
		AuthMode:             "none",
		AuthKey:              "k",
		AllowPrivateEndpoint: true,
	}); err == nil {
		t.Fatal("expected error for cdn_auth_mode='none'")
	}
	if _, err := NewEdgeOneSigner(EdgeOneConfig{
		BaseURL:              "https://cdn.example.com",
		AuthMode:             CDNAuthModeEdgeOneTypeD,
		AuthKey:              "k",
		TimeFormat:           "invalid",
		AllowPrivateEndpoint: true,
	}); err == nil {
		t.Fatal("expected error for invalid TimeFormat")
	}
}
