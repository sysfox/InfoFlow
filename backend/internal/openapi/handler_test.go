package openapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedSpecValidOpenAPI31(t *testing.T) {
	raw := Spec()
	if len(raw) == 0 {
		t.Fatal("embedded spec.json is empty")
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid JSON in spec.json: %v", err)
	}

	if ver, _ := doc["openapi"].(string); ver != "3.1.0" {
		t.Fatalf("openapi version = %q, want 3.1.0", ver)
	}
	info, ok := doc["info"].(map[string]any)
	if !ok || info["title"] == "" || info["version"] == "" {
		t.Fatalf("missing required info title/version: %#v", doc["info"])
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok || len(paths) < 10 {
		t.Fatalf("expected >=10 documented paths, got %d", len(paths))
	}
	for _, required := range []string{
		"/auth/login",
		"/workspaces",
		"/workspaces/{wsId}/insights",
		"/workspaces/{wsId}/projects/{projId}/issues",
		"/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/rollover",
		"/workspaces/{wsId}/pages",
		"/workspaces/{wsId}/search",
		"/openapi.json",
	} {
		if _, exists := paths[required]; !exists {
			t.Errorf("spec.json missing expected path %q", required)
		}
	}

	// Ensure zero external CDN / remote URL references.
	s := string(raw)
	for _, forbidden := range []string{"http://", "https://", "cdn.", "unpkg.com", "jsdelivr.net"} {
		if strings.Contains(s, forbidden) {
			t.Errorf("spec.json must not contain external reference %q", forbidden)
		}
	}
}

func TestServeSpecHandler(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
	rec := httptest.NewRecorder()
	ServeSpec(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("expected X-Content-Type-Options: nosniff")
	}

	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("response is not valid JSON: %v", err)
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/openapi.json", nil)
	postRec := httptest.NewRecorder()
	ServeSpec(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", postRec.Code)
	}
}
