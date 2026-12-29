package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandlerMatchesBuildTag(t *testing.T) {
	if !Embedded {
		if h := Handler(); h != nil {
			t.Fatalf("expected nil Handler() when Embedded=false, got %T", h)
		}
		return
	}

	h := Handler()
	if h == nil {
		t.Fatal("expected non-nil Handler() when Embedded=true")
	}

	// Verify API/health routes never fall back to index.html.
	for _, p := range []string{"/api/v1/unknown", "/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", p, rec.Code)
		}
	}
}

func TestEmbeddedSPAHandlerFallbackAndAssets(t *testing.T) {
	if Embedded {
		h := Handler()
		req := httptest.NewRequest(http.MethodGet, "/workspaces/demo/issues", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("SPA fallback status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("Content-Type = %q, want text/html*", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("Cache-Control = %q, want no-cache", cc)
		}
		return
	}

	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not in PATH; skipping embed_enabled.go behavioral verification")
	}

	srcBytes, err := os.ReadFile("embed_enabled.go")
	if err != nil {
		t.Fatalf("read embed_enabled.go: %v", err)
	}

	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module webuispatest\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "embed_enabled.go"), srcBytes, 0o600); err != nil {
		t.Fatalf("write embed_enabled.go: %v", err)
	}

	distDir := filepath.Join(tmpDir, "dist")
	if err := os.MkdirAll(filepath.Join(distDir, "assets"), 0o750); err != nil {
		t.Fatalf("mkdir dist/assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><html><body>InfoFlow SPA</body></html>"), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "theme-init.js"), []byte("window.__theme='dark';"), 0o600); err != nil {
		t.Fatalf("write theme-init.js: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "assets", "app.12345.js"), []byte("console.log('infoflow');"), 0o600); err != nil {
		t.Fatalf("write asset js: %v", err)
	}

	harnessTest := `//go:build embed_ui

package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbedEnabledBehavior(t *testing.T) {
	if !Embedded {
		t.Fatal("expected Embedded=true")
	}
	h := Handler()
	if h == nil {
		t.Fatal("expected non-nil Handler()")
	}

	// 1. Root serves index.html with no-cache.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "InfoFlow SPA") {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}

	// 2. Client-side SPA route falls back to index.html.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces/acme/projects/gen/issues/42", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "InfoFlow SPA") {
		t.Fatalf("SPA fallback = %d %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("SPA fallback Cache-Control = %q", cc)
	}

	// 3. Hashed assets under /assets/ are served with immutable cache header.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.12345.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "infoflow") {
		t.Fatalf("GET /assets/app.12345.js = %d %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("asset Cache-Control = %q, want immutable", cc)
	}

	// 4. Root static file (theme-init.js) is served directly without immutable cache header.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/theme-init.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "__theme") {
		t.Fatalf("GET /theme-init.js = %d %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); strings.Contains(cc, "immutable") {
		t.Fatalf("theme-init.js should not be immutable, got %q", cc)
	}

	// 5. Directory path (/assets) falls back to index.html instead of directory listing.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "InfoFlow SPA") {
		t.Fatalf("GET /assets = %d %q", rec.Code, rec.Body.String())
	}

	// 6. API and health probes always return 404 (never index.html).
	for _, p := range []string{"/api/v1/missing", "/healthz", "/readyz"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, rec.Code)
		}
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "embed_behavior_test.go"), []byte(harnessTest), 0o600); err != nil {
		t.Fatalf("write harness test: %v", err)
	}

	cmd := exec.Command(goBin, "test", "-tags=embed_ui", "-count=1", "-v", ".")
	cmd.Dir = tmpDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("embed_ui verification failed: %v\n%s", err, string(out))
	}
}
