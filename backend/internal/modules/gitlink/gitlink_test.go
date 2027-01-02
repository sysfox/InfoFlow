package gitlink

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type trackingReader struct {
	data       []byte
	offset     int
	readCalled bool
}

func (tr *trackingReader) Read(p []byte) (int, error) {
	tr.readCalled = true
	if tr.offset >= len(tr.data) {
		return 0, errors.New("unexpected EOF")
	}
	n := copy(p, tr.data[tr.offset:])
	tr.offset += n
	return n, nil
}

func (tr *trackingReader) Close() error { return nil }

func signSHA256(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestCryptoRoundTripAndTokenHash(t *testing.T) {
	enc, err := encryptSecret("server-secret", "webhook-secret")
	if err != nil {
		t.Fatalf("encryptSecret failed: %v", err)
	}
	dec, err := decryptSecret("server-secret", enc)
	if err != nil || dec != "webhook-secret" {
		t.Fatalf("decryptSecret mismatch: %q err=%v", dec, err)
	}
	if _, err := decryptSecret("other-secret", enc); err == nil {
		t.Fatal("expected decryption failure with wrong key")
	}
	if hashToken("abc") != hashToken("abc") || hashToken("abc") == hashToken("abd") {
		t.Fatal("hashToken must be deterministic and collision-resistant")
	}
}

func TestVerifyWebhookRequest(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/main"}`)
	secret := "super-secret"

	// GitHub
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", signSHA256(secret, body))
	if !verifyWebhookRequest("github", secret, req, body) {
		t.Fatal("expected valid github signature")
	}
	if verifyWebhookRequest("github", secret, req, []byte(`{"tampered":true}`)) {
		t.Fatal("expected tampered github body to fail")
	}

	// Gitea
	reqGitea := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqGitea.Header.Set("X-Gitea-Signature", strings.TrimPrefix(signSHA256(secret, body), "sha256="))
	if !verifyWebhookRequest("gitea", secret, reqGitea, body) {
		t.Fatal("expected valid gitea signature")
	}

	// GitLab
	reqGL := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqGL.Header.Set("X-Gitlab-Token", secret)
	if !verifyWebhookRequest("gitlab", secret, reqGL, body) {
		t.Fatal("expected valid gitlab token")
	}
	reqGL.Header.Set("X-Gitlab-Token", "wrong")
	if verifyWebhookRequest("gitlab", secret, reqGL, body) {
		t.Fatal("expected invalid gitlab token to fail")
	}

	// Generic
	reqGen := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqGen.Header.Set("X-Webhook-Token", secret)
	if !verifyWebhookRequest("generic", secret, reqGen, body) {
		t.Fatal("expected valid generic token")
	}
}

func TestParseWebhookLinksAndSanitizeURL(t *testing.T) {
	if sanitizeExternalURL("javascript:alert(1)") != "" {
		t.Fatal("javascript URL must be blocked")
	}
	if sanitizeExternalURL("https://github.com/org/repo/pull/1") == "" {
		t.Fatal("https URL must be allowed")
	}

	payload := map[string]any{
		"action": "closed",
		"pull_request": map[string]any{
			"number":   42,
			"title":    "Fix PROJ-101 race",
			"body":     "Also addresses PROJ-102",
			"state":    "closed",
			"merged":   true,
			"html_url": "https://github.com/org/repo/pull/42",
			"head":     map[string]any{"ref": "feat/PROJ-103-fix"},
			"user":     map[string]any{"login": "alice"},
		},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	links := parseWebhookLinks("github", req, body)
	if len(links) != 1 || links[0].Kind != "pr" || !links[0].Merged || len(links[0].Issues) != 3 {
		t.Fatalf("unexpected parsed links: %+v", links)
	}
}

func TestValidateIssueLinkMetadata(t *testing.T) {
	if got, err := validateIssueLinkMetadata(nil); err != nil || string(got) != `{}` {
		t.Fatalf("expected empty object for nil metadata, got %s err=%v", got, err)
	}
	if _, err := validateIssueLinkMetadata(json.RawMessage(`["array"]`)); err == nil {
		t.Fatal("expected array metadata to fail")
	}
	oversized := `{"pad":"` + strings.Repeat("x", maxIssueLinkMetadataBytes) + `"}`
	if _, err := validateIssueLinkMetadata(json.RawMessage(oversized)); err == nil {
		t.Fatal("expected oversized metadata to fail")
	}
	okMeta, err := validateIssueLinkMetadata(json.RawMessage(`{"sha":"abc123"}`))
	if err != nil || string(okMeta) != `{"sha":"abc123"}` {
		t.Fatalf("expected valid metadata, got %s err=%v", okMeta, err)
	}
}

func newWebhookRouter(h *Handler) *chi.Mux {
	r := chi.NewRouter()
	h.RegisterPublicRoutes(r)
	return r
}

func TestHandleWebhookChecksTokenBeforeReadingBody(t *testing.T) {
	h := NewHandler(nil, nil, "signing-secret", "")
	h.lookupWebhook = func(_ context.Context, _ string) (webhookIntegrationRecord, error) {
		return webhookIntegrationRecord{}, errors.New("not found")
	}

	router := newWebhookRouter(h)
	tr := &trackingReader{data: []byte(`{"ref":"refs/heads/main"}`)}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/git/unknown-token", tr)
	req.RemoteAddr = "203.0.113.10:12345"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if tr.readCalled {
		t.Fatal("request body must NOT be read when token lookup fails")
	}

	// Disabled integration must also return 404 without reading body.
	h.lookupWebhook = func(_ context.Context, _ string) (webhookIntegrationRecord, error) {
		return webhookIntegrationRecord{id: uuid.New(), isEnabled: false}, nil
	}
	tr2 := &trackingReader{data: []byte(`{"ref":"refs/heads/main"}`)}
	req2 := httptest.NewRequest(http.MethodPost, "/webhooks/git/disabled-token", tr2)
	req2.RemoteAddr = "203.0.113.11:12345"
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for disabled integration, got %d", rec2.Code)
	}
	if tr2.readCalled {
		t.Fatal("request body must NOT be read for disabled integration")
	}
}

func TestHandleWebhookSignaturePayloadLimitAndRateLimit(t *testing.T) {
	secretEnc, err := encryptSecret("signing-secret", "whsec")
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	h := NewHandler(nil, nil, "signing-secret", "")
	h.lookupWebhook = func(_ context.Context, _ string) (webhookIntegrationRecord, error) {
		lookups++
		return webhookIntegrationRecord{
			id:        uuid.New(),
			wsID:      uuid.New(),
			projID:    uuid.New(),
			provider:  "github",
			secretEnc: secretEnc,
			isEnabled: true,
			autoLink:  false,
		}, nil
	}
	router := newWebhookRouter(h)

	// Invalid signature -> 401
	body := []byte(`{"commits":[]}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/git/valid-tok", bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.20:1000"
	req.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", rec.Code)
	}

	// Oversized body (> 5 MiB) -> 413
	big := bytes.Repeat([]byte("a"), maxWebhookBodyBytes+1)
	reqBig := httptest.NewRequest(http.MethodPost, "/webhooks/git/valid-tok", bytes.NewReader(big))
	reqBig.RemoteAddr = "203.0.113.21:1000"
	recBig := httptest.NewRecorder()
	router.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", recBig.Code)
	}

	// Exhaust per-token rate limit (already used 2 calls above).
	for i := 2; i < webhookTokenLimitPerMin; i++ {
		r := httptest.NewRequest(http.MethodPost, "/webhooks/git/valid-tok", bytes.NewReader(body))
		r.RemoteAddr = fmt.Sprintf("203.0.113.%d:1000", 50+i)
		r.Header.Set("X-Hub-Signature-256", signSHA256("whsec", body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on request %d, got %d", i+1, w.Code)
		}
	}
	lookupsBeforeRL := lookups
	rRL := httptest.NewRequest(http.MethodPost, "/webhooks/git/valid-tok", bytes.NewReader(body))
	rRL.RemoteAddr = "198.51.100.99:1000"
	wRL := httptest.NewRecorder()
	router.ServeHTTP(wRL, rRL)
	if wRL.Code != http.StatusTooManyRequests || wRL.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected 429 with Retry-After=60, got code=%d header=%q", wRL.Code, wRL.Header().Get("Retry-After"))
	}
	if lookups != lookupsBeforeRL {
		t.Fatal("rate-limited request must not hit DB lookup")
	}

	// Memory bound check on limiter.
	lim := newWebhookRateLimiter(4)
	now := time.Now().UTC()
	for i := 0; i < 40; i++ {
		lim.allow(fmt.Sprintf("k-%d", i), 1, time.Hour, now)
	}
	if len(lim.entries) > 4 {
		t.Fatalf("webhook limiter exceeded maxKeys=4: got %d", len(lim.entries))
	}
}

func TestExtractIdentifiersFlexible(t *testing.T) {
	got := extractIdentifiers(
		"feat: resolve PROJ-42 and ops_1-7",
		"fix my.proj-3 (123-9) 核心-12",
		"duplicate PROJ-42",
	)
	want := []string{"PROJ-42", "ops_1-7", "my.proj-3", "123-9", "核心-12"}
	if len(got) != len(want) {
		t.Fatalf("extractIdentifiers = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("extractIdentifiers[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}
}

func TestExtractIdentifiersHyphenated(t *testing.T) {
	got := extractIdentifiers("feat: resolve FE-CORE-42 and feature/fix-FE-CORE-7")
	want := []string{"FE-CORE-42", "CORE-42", "fix-FE-CORE-7", "FE-CORE-7", "CORE-7"}
	if len(got) != len(want) {
		t.Fatalf("extractIdentifiers = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("extractIdentifiers[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}
}
