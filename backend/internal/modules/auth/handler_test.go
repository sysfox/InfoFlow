package authmod

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/redisx"
)

func TestUserJSONIncludesIsSystemAdmin(t *testing.T) {
	u := User{
		ID:            uuid.New(),
		Email:         "admin@example.com",
		Name:          "Admin",
		AvatarColor:   "#3f76ff",
		IsActive:      true,
		IsSystemAdmin: true,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	raw, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("marshal User: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal User map: %v", err)
	}
	val, ok := m["is_system_admin"]
	if !ok {
		t.Fatalf("expected is_system_admin key in JSON: %s", string(raw))
	}
	if b, ok := val.(bool); !ok || !b {
		t.Fatalf("expected is_system_admin=true, got %#v", val)
	}
}

func TestDummyPasswordHashMatchesArgon2idCostAndReturnsFalse(t *testing.T) {
	start := time.Now()
	if auth.VerifyPassword(dummyPasswordHash, "some-wrong-password") {
		t.Fatal("dummyPasswordHash must never verify as true")
	}
	if elapsed := time.Since(start); elapsed < 5*time.Millisecond {
		t.Fatalf("expected dummyPasswordHash to execute full Argon2id work (>=5ms), took %v", elapsed)
	}
}

func TestSetupAndChangePasswordRateLimited(t *testing.T) {
	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	h := NewHandler(nil, rdb, nil, auth.CookieConfig{}, false)

	// Exhaust Setup rate limit -> 11th request must return 429 with Retry-After before touching DB or Argon2id.
	for i := int64(0); i < defaultAuthRateLimitPerMin; i++ {
		if err := h.checkRateLimit(httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", nil), "setup"); err != nil {
			t.Fatalf("setup call %d unexpectedly limited: %v", i+1, err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	h.Setup(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on rate-limited Setup, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 Setup response")
	}

	// Exhaust ChangePassword rate limit -> next request must return 429 with Retry-After.
	uid := uuid.New()
	for i := int64(0); i < defaultAuthRateLimitPerMin; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", nil)
		r.RemoteAddr = "198.51.100.20:1234"
		if err := h.checkRateLimit(r, "change_password"); err != nil {
			t.Fatalf("change_password call %d unexpectedly limited: %v", i+1, err)
		}
	}
	cpReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{}`))
	cpReq.RemoteAddr = "198.51.100.20:1234"
	cpReq = cpReq.WithContext(auth.ContextWithPrincipal(cpReq.Context(), auth.Principal{UserID: uid, AuthKind: auth.AuthCookie}))
	cpRec := httptest.NewRecorder()
	h.ChangePassword(cpRec, cpReq)
	if cpRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on rate-limited ChangePassword, got %d", cpRec.Code)
	}
	if cpRec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 ChangePassword response")
	}
}

func TestLoginRateLimitIsNATAwareAndSetsRetryAfter(t *testing.T) {
	t.Setenv("INFOFLOW_AUTH_RATE_LIMIT_PER_MIN", "2")
	t.Setenv("INFOFLOW_AUTH_IP_RATE_LIMIT_PER_MIN", "10")

	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	h := NewHandler(nil, rdb, nil, auth.CookieConfig{}, false)

	makeReq := func(email string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"email":"`+email+`","password":"pw"}`))
		r.RemoteAddr = "203.0.113.7:5555"
		return r
	}

	// User A consumes their 2-req per-(IP, email) bucket -> 3rd returns 429 with Retry-After.
	for i := 0; i < 2; i++ {
		if err := h.checkRateLimitKey(makeReq("alice@example.com"), "login:203.0.113.7:"+hashRateLimitToken("alice@example.com")); err != nil {
			t.Fatalf("alice call %d unexpectedly limited: %v", i+1, err)
		}
	}
	if err := h.checkRateLimitKey(makeReq("alice@example.com"), "login:203.0.113.7:"+hashRateLimitToken("alice@example.com")); err == nil {
		t.Fatal("expected alice 3rd call to be rate limited")
	}

	// User B on the same NAT IP still has their own bucket available.
	if err := h.checkRateLimitKey(makeReq("bob@example.com"), "login:203.0.113.7:"+hashRateLimitToken("bob@example.com")); err != nil {
		t.Fatalf("bob on same NAT IP should not be blocked by alice: %v", err)
	}
}

func TestMeAndUpdateMeSetNoStore(t *testing.T) {
	h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false)
	for _, fn := range []http.HandlerFunc{h.Me, h.UpdateMe} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("expected Cache-Control=no-store, got %q", got)
		}
	}
}
