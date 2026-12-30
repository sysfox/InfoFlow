package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
)

func newTestConfig(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		CORSOrigins:       []string{"https://app.infoflow.test"},
		AllowRegistration: false,
		CookieSecure:      false,
		SigningSecret:     "test-signing-secret-0123456789abcdef0123456789abcdef",
		SessionTTL:        24 * time.Hour,
		MaxUploadMB:       10,
		ServeUI:           false,
		RateLimitPerMin:   100,
		AgentReleasesDir:  t.TempDir(),
		AgentMaxBinaryMB:  32,
	}
}

func newTestRouter(t *testing.T, cfg *config.Config, deps RuntimeDeps) (http.Handler, *redisx.Client) {
	t.Helper()
	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	store, err := storage.NewLocalDiskStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}
	h := NewWithRuntime(cfg, db.WrapSinglePool(nil), rdb, store, deps)
	return h, rdb
}

func TestRouterMiddlewareChain_RequestIDSecurityHeadersCORSAndTelemetry(t *testing.T) {
	cfg := newTestConfig(t)
	collector := telemetry.NewHTTPCollector(500 * time.Millisecond)
	h, _ := newTestRouter(t, cfg, RuntimeDeps{HTTPCollector: collector})

	t.Run("generates request id and sets security headers on healthz", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Header().Get("X-Request-ID") == "" {
			t.Fatal("expected generated X-Request-ID header")
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("X-Frame-Options = %q, want DENY", got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Fatalf("Referrer-Policy = %q, want strict-origin-when-cross-origin", got)
		}
	})

	t.Run("echoes valid X-Request-ID and replaces overly long value", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set("X-Request-ID", "req-abc-123")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("X-Request-ID"); got != "req-abc-123" {
			t.Fatalf("X-Request-ID = %q, want req-abc-123", got)
		}

		longID := strings.Repeat("x", 80)
		req2 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req2.Header.Set("X-Request-ID", longID)
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if got := rec2.Header().Get("X-Request-ID"); got == "" || got == longID {
			t.Fatalf("expected overly long X-Request-ID to be replaced, got %q", got)
		}
	})

	t.Run("CORS allows configured origin and blocks untrusted origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/me", nil)
		req.Header.Set("Origin", "https://app.infoflow.test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.infoflow.test" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want configured origin", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want true", got)
		}

		badReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		badReq.Header.Set("Origin", "https://evil.example")
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if got := badRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected empty Access-Control-Allow-Origin for untrusted origin, got %q", got)
		}
	})

	// Non-/healthz API request should be recorded by HTTPCollector (whereas /healthz pings are skipped).
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	apiRec := httptest.NewRecorder()
	h.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/auth/me status = %d, want 401", apiRec.Code)
	}

	snap := collector.Snapshot(false)
	if snap.TotalRequests != 2 {
		t.Fatalf("expected HTTPCollector to record 2 non-healthz requests (OPTIONS + GET /auth/me), got TotalRequests=%d", snap.TotalRequests)
	}
	if snap.AuthErrors != 1 {
		t.Fatalf("expected AuthErrors=1, got %d", snap.AuthErrors)
	}
}

func TestRouterRateLimitAndExemptions(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.RateLimitPerMin = 2
	h, _ := newTestRouter(t, cfg, RuntimeDeps{})

	clientAddr := "198.51.100.77:5555"
	for i := 1; i <= 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.RemoteAddr = clientAddr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("request %d status = %d, want 401 (unauthenticated but not rate-limited)", i, rec.Code)
		}
		if got := rec.Header().Get("X-RateLimit-Limit"); got != "2" {
			t.Fatalf("X-RateLimit-Limit = %q, want 2", got)
		}
	}

	// 3rd request from same IP must hit rate limit.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req3.RemoteAddr = clientAddr
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd request status = %d, want 429 (body=%s)", rec3.Code, rec3.Body.String())
	}
	if rec3.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}

	// Health checks, SSE, and agent/terminal WS paths must remain exempt even when IP is limited.
	exemptPaths := []string{
		"/healthz",
		"/readyz",
		"/api/v1/workspaces/" + uuid.New().String() + "/events",
		"/api/v1/workspaces/" + uuid.New().String() + "/nodes/" + uuid.New().String() + "/terminal/ws",
	}
	for _, p := range exemptPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.RemoteAddr = clientAddr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("exempt path %s unexpectedly returned 429", p)
		}
	}
}

func TestRouterAuthAndPublicGuards(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.AllowRegistration = false
	h, _ := newTestRouter(t, cfg, RuntimeDeps{})

	t.Run("protected routes enforce RequireAuth", func(t *testing.T) {
		wsID := uuid.New().String()
		projID := uuid.New().String()
		protected := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/v1/auth/me"},
			{http.MethodPatch, "/api/v1/auth/me"},
			{http.MethodPost, "/api/v1/auth/password"},
			{http.MethodGet, "/api/v1/tokens"},
			{http.MethodPost, "/api/v1/tokens"},
			{http.MethodGet, "/api/v1/workspaces"},
			{http.MethodPost, "/api/v1/workspaces"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/projects"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/projects/" + projID + "/cycles"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/projects/" + projID + "/modules"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/search?q=hi"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/events"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/nodes"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/nodes/releases/" + uuid.New().String() + "/download-url"},
			{http.MethodGet, "/api/v1/admin/overview"},
			{http.MethodGet, "/api/v1/admin/migrations"},
			{http.MethodGet, "/api/v1/admin/backups"},
			{http.MethodPost, "/api/v1/admin/backups"},
			{http.MethodGet, "/api/v1/admin/storage/settings"},
			{http.MethodPatch, "/api/v1/admin/storage/settings"},
			{http.MethodPost, "/api/v1/admin/storage/test"},
			{http.MethodPost, "/api/v1/admin/storage/migrate-local"},
			{http.MethodGet, "/api/v1/admin/storage/migrate-local"},
			{http.MethodGet, "/api/v1/workspaces/" + wsID + "/compute/bundles"},
			{http.MethodPost, "/api/v1/workspaces/" + wsID + "/compute/bundles/init"},
			{http.MethodPost, "/api/v1/workspaces/" + wsID + "/compute/bundles/" + uuid.New().String() + "/complete"},
			{http.MethodDelete, "/api/v1/workspaces/" + wsID + "/compute/bundles/" + uuid.New().String()},
			{http.MethodPost, "/api/v1/workspaces/" + wsID + "/compute/jobs/" + uuid.New().String() + "/artifacts/archive/retry"},
		}
		for _, tc := range protected {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s status = %d, want 401 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("register returns 403 REGISTRATION_DISABLED when disabled", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewBufferString(`{"email":"a@b.com","name":"A","password":"password123"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Error.Code != "REGISTRATION_DISABLED" {
			t.Fatalf("code = %q, want REGISTRATION_DISABLED", env.Error.Code)
		}
	})

	t.Run("public logout works via OptionalAuth and clears cookie", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("logout status = %d, want 204", rec.Code)
		}
		var cleared bool
		for _, c := range rec.Result().Cookies() {
			if c.Name == auth.CookieName && c.MaxAge < 0 {
				cleared = true
			}
		}
		if !cleared {
			t.Fatal("expected logout to clear session cookie")
		}
	})

	t.Run("public install script returns shell script without CR bytes", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/install.sh", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("install.sh status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "\r") {
			t.Fatal("install.sh response must not contain CR bytes")
		}
	})
}

func TestRouterNewAndRouteRegistration(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.ServeUI = true
	cfg.TrustedProxies = []string{"not-a-valid-ip"} // should log warning, not panic

	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()
	store, err := storage.NewLocalDiskStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}

	h := New(cfg, db.WrapSinglePool(nil), rdb, store)
	routes, ok := h.(chi.Routes)
	if !ok {
		t.Fatalf("expected chi.Routes implementation, got %T", h)
	}

	seen := map[string]bool{}
	err = chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		seen[method+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	required := []string{
		"GET /healthz",
		"GET /readyz",
		"GET /api/v1/system/status",
		"POST /api/v1/auth/setup",
		"POST /api/v1/auth/login",
		"POST /api/v1/auth/logout",
		"GET /api/v1/tokens",
		"POST /api/v1/tokens",
		"DELETE /api/v1/tokens/{tokenId}",
		"GET /api/v1/workspaces/{wsId}/projects/{projId}/cycles",
		"GET /api/v1/workspaces/{wsId}/projects/{projId}/modules",
		"GET /api/v1/workspaces/{wsId}/search",
		"GET /api/v1/workspaces/{wsId}/events",
		"GET /api/v1/workspaces/{wsId}/nodes/releases/{releaseId}/download-url",
		"GET /api/v1/workspaces/{wsId}/slicer/compute-nodes",
		"POST /api/v1/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/health",
		"POST /api/v1/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/install",
		"POST /api/v1/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/slice",
		"POST /api/v1/workspaces/{wsId}/nodes/releases",
		"POST /api/v1/workspaces/{wsId}/nodes/{nodeId}/terminal/ticket",
		"GET /api/v1/workspaces/{wsId}/nodes/{nodeId}/terminal/ws",
		"GET /api/v1/admin/overview",
		"GET /api/v1/admin/migrations",
		"POST /api/v1/admin/backups",
		"GET /api/v1/admin/metrics/live",
		"GET /api/v1/admin/reports",
		"GET /api/v1/admin/storage/settings",
		"PATCH /api/v1/admin/storage/settings",
		"POST /api/v1/admin/storage/test",
		"POST /api/v1/admin/storage/migrate-local",
		"GET /api/v1/admin/storage/migrate-local",
		"GET /api/v1/workspaces/{wsId}/compute/bundles",
		"POST /api/v1/workspaces/{wsId}/compute/bundles/init",
		"POST /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}/complete",
		"DELETE /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}",
		"PUT /api/v1/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed",
		"POST /api/v1/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed",
		"POST /api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/archive/retry",
	}
	for _, rKey := range required {
		if !seen[rKey] {
			t.Errorf("expected route %q to be registered", rKey)
		}
	}
}

func TestRouterMiddlewareGuards_SessionOnlyAndSystemOwner(t *testing.T) {
	r := chi.NewRouter()
	r.Group(func(g chi.Router) {
		g.Use(auth.RequireSessionOnly)
		g.Post("/session-only", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	})
	r.Group(func(g chi.Router) {
		g.Use(auth.RequireSystemOwner(nil))
		g.Get("/system-owner", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	})

	// PAT rejected by RequireSessionOnly with 403 SESSION_REQUIRED.
	reqPAT := httptest.NewRequest(http.MethodPost, "/session-only", nil)
	reqPAT = reqPAT.WithContext(auth.ContextWithPrincipal(reqPAT.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthPAT,
	}))
	recPAT := httptest.NewRecorder()
	r.ServeHTTP(recPAT, reqPAT)
	if recPAT.Code != http.StatusForbidden || !strings.Contains(recPAT.Body.String(), `"SESSION_REQUIRED"`) {
		t.Fatalf("PAT on RequireSessionOnly = %d (%s), want 403 SESSION_REQUIRED", recPAT.Code, recPAT.Body.String())
	}

	// Interactive session allowed by RequireSessionOnly.
	reqSess := httptest.NewRequest(http.MethodPost, "/session-only", nil)
	reqSess = reqSess.WithContext(auth.ContextWithPrincipal(reqSess.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthCookie,
	}))
	recSess := httptest.NewRecorder()
	r.ServeHTTP(recSess, reqSess)
	if recSess.Code != http.StatusOK {
		t.Fatalf("session on RequireSessionOnly = %d, want 200", recSess.Code)
	}

	// Missing principal rejected by RequireSystemOwner with 401.
	reqAnon := httptest.NewRequest(http.MethodGet, "/system-owner", nil)
	recAnon := httptest.NewRecorder()
	r.ServeHTTP(recAnon, reqAnon)
	if recAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anon on RequireSystemOwner = %d, want 401", recAnon.Code)
	}
}

func TestEmbeddedUIHandlerGuardsSetupAfterInitialization(t *testing.T) {
	uiOK := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("spa-index"))
	})

	t.Run("uninitialized allows GET /setup", func(t *testing.T) {
		h := newEmbeddedUIHandler(func(_ context.Context) (bool, error) {
			return false, nil
		}, uiOK)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/setup", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "spa-index" {
			t.Fatalf("GET /setup = %d %q, want 200 spa-index", rec.Code, rec.Body.String())
		}
	})

	t.Run("initialized redirects GET/HEAD /setup and rejects non-GET methods", func(t *testing.T) {
		h := newEmbeddedUIHandler(func(_ context.Context) (bool, error) {
			return true, nil
		}, uiOK)

		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/setup"},
			{http.MethodGet, "/setup/"},
			{http.MethodGet, "/setup/extra"},
			{http.MethodHead, "/setup"},
		} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code != http.StatusFound {
				t.Fatalf("%s %s status = %d, want 302", tc.method, tc.path, rec.Code)
			}
			if got := rec.Header().Get("Location"); got != "/" {
				t.Fatalf("%s %s Location = %q, want /", tc.method, tc.path, got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s %s Cache-Control = %q, want no-store", tc.method, tc.path, got)
			}
		}

		postRec := httptest.NewRecorder()
		h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/setup", nil))
		if postRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /setup status = %d, want 405", postRec.Code)
		}
		if got := postRec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("POST /setup Allow = %q, want GET, HEAD", got)
		}
		if got := postRec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("POST /setup Cache-Control = %q, want no-store", got)
		}

		for _, p := range []string{"/", "/login"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if rec.Code != http.StatusOK || rec.Body.String() != "spa-index" {
				t.Fatalf("GET %s = %d %q, want 200 spa-index", p, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("db error falls through to ui handler for frontend fail-closed handling", func(t *testing.T) {
		h := newEmbeddedUIHandler(func(_ context.Context) (bool, error) {
			return false, errors.New("db down")
		}, uiOK)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/setup", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "spa-index" {
			t.Fatalf("GET /setup on db error = %d %q, want 200 spa-index", rec.Code, rec.Body.String())
		}
	})
}

func TestRouterMCPMountRequiresAuth(t *testing.T) {
	cfg := newTestConfig(t)
	called := false
	mcpStub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	h, _ := newTestRouter(t, cfg, RuntimeDeps{MCP: mcpStub})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous POST /api/v1/mcp status = %d, want 401", rec.Code)
	}
	if called {
		t.Fatal("MCP handler must not be invoked without authentication")
	}
}
