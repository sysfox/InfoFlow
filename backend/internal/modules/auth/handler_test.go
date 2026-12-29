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

	// Exhaust Setup rate limit (10/min) -> 11th request must return 429 before touching DB or Argon2id.
	for i := 0; i < rateLimitPerMinute; i++ {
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

	// Exhaust ChangePassword rate limit -> next request must return 429.
	uid := uuid.New()
	for i := 0; i < rateLimitPerMinute; i++ {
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
}
