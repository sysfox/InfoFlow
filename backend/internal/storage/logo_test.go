package storage

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func makeLogoTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{R: 10, G: 100, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBuildKeyLogos(t *testing.T) {
	scopeID := uuid.New().String()
	logoID := uuid.New().String()

	wsKey, err := BuildKey("", KeySpec{
		Domain:   DomainLogos,
		Kind:     "workspaces",
		ScopeID:  scopeID,
		ObjectID: logoID,
		Ext:      ".png",
	})
	if err != nil {
		t.Fatalf("BuildKey workspace logo: %v", err)
	}
	wantWS := "logos/workspaces/" + scopeID + "/" + logoID + ".png"
	if wsKey != wantWS {
		t.Fatalf("got %q, want %q", wsKey, wantWS)
	}

	projKey, err := BuildKey("pref/a", KeySpec{
		Domain:   DomainLogos,
		Kind:     "projects",
		ScopeID:  scopeID,
		ObjectID: logoID,
		Ext:      ".webp",
	})
	if err != nil {
		t.Fatalf("BuildKey project logo: %v", err)
	}
	wantProj := "pref/a/logos/projects/" + scopeID + "/" + logoID + ".webp"
	if projKey != wantProj {
		t.Fatalf("got %q, want %q", projKey, wantProj)
	}

	if _, err := BuildKey("", KeySpec{Domain: DomainLogos, Kind: "users", ScopeID: scopeID, ObjectID: logoID, Ext: ".png"}); err == nil {
		t.Fatal("expected error for invalid logo kind")
	}
	if _, err := BuildKey("", KeySpec{Domain: DomainLogos, Kind: "workspaces", ScopeID: "bad", ObjectID: logoID, Ext: ".png"}); err == nil {
		t.Fatal("expected error for invalid scope id")
	}
}

func TestValidateLogoMIME(t *testing.T) {
	pngBytes := makeLogoTestPNG(t)
	gifBytes := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	webpBytes := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")

	for _, tc := range []struct {
		name   string
		ct     string
		data   []byte
		wantCT string
		wantEx string
	}{
		{"png", "image/png", pngBytes, "image/png", ".png"},
		{"png octet-stream", "application/octet-stream", pngBytes, "image/png", ".png"},
		{"jpeg", "image/jpeg", jpegBytes, "image/jpeg", ".jpg"},
		{"gif", "image/gif", gifBytes, "image/gif", ".gif"},
		{"webp", "image/webp", webpBytes, "image/webp", ".webp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct, ext, err := ValidateLogoMIME(tc.ct, tc.data)
			if err != nil || ct != tc.wantCT || ext != tc.wantEx {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, nil)", ct, ext, err, tc.wantCT, tc.wantEx)
			}
		})
	}

	for _, tc := range []struct {
		name string
		ct   string
		data []byte
	}{
		{"empty", "image/png", nil},
		{"svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"svg spoofed as png", "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"html", "text/html", []byte(`<html><body>x</body></html>`)},
		{"mismatch header", "image/jpeg", pngBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ValidateLogoMIME(tc.ct, tc.data); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestSignVerifyAndResolveLogoURL(t *testing.T) {
	ctx := context.Background()
	secret := "test-logo-secret"
	wsID := uuid.New()
	projID := uuid.New()
	key := "logos/workspaces/" + wsID.String() + "/" + uuid.New().String() + ".png"

	wsURL := ResolveWorkspaceLogoURL(ctx, nil, secret, wsID, BackendLocal, "", key, "image/png")
	if !strings.HasPrefix(wsURL, "/api/v1/workspaces/"+wsID.String()+"/logo?") {
		t.Fatalf("unexpected workspace logo url: %q", wsURL)
	}
	u, err := url.Parse(wsURL)
	if err != nil {
		t.Fatal(err)
	}
	exp, _ := strconv.ParseInt(u.Query().Get("exp"), 10, 64)
	sig := u.Query().Get("sig")
	if !VerifyLogo(secret, LogoScopeWorkspace, wsID.String(), key, exp, sig) {
		t.Fatal("expected valid workspace logo signature")
	}
	if VerifyLogo(secret, LogoScopeProject, wsID.String(), key, exp, sig) {
		t.Fatal("workspace signature must not validate as project scope")
	}
	if VerifyLogo(secret, LogoScopeWorkspace, wsID.String(), key+".other", exp, sig) {
		t.Fatal("signature must fail when key changes")
	}
	past := time.Now().Add(-time.Minute).Unix()
	pastSig := SignLogo(secret, LogoScopeWorkspace, wsID.String(), key, past)
	if VerifyLogo(secret, LogoScopeWorkspace, wsID.String(), key, past, pastSig) {
		t.Fatal("expired signature must fail")
	}

	projKey := "logos/projects/" + projID.String() + "/" + uuid.New().String() + ".png"
	projURL := ResolveProjectLogoURL(ctx, nil, secret, wsID, projID, BackendLocal, "", projKey, "image/png")
	if !strings.HasPrefix(projURL, "/api/v1/workspaces/"+wsID.String()+"/projects/"+projID.String()+"/logo?") {
		t.Fatalf("unexpected project logo url: %q", projURL)
	}
	if got := ResolveWorkspaceLogoURL(ctx, nil, secret, wsID, "", "", "", ""); got != "" {
		t.Fatalf("expected empty url when unset, got %q", got)
	}
}
