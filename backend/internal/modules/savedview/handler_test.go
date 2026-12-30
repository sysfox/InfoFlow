package savedview

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestOptionalJSONUnmarshal(t *testing.T) {
	var req updateViewRequest
	if err := json.Unmarshal([]byte(`{"name":"v"}`), &req); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if req.Filters.set {
		t.Fatal("expected filters unset")
	}
	if err := json.Unmarshal([]byte(`{"filters":{"priority":"high"},"sort":null}`), &req); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !req.Filters.set || string(req.Filters.value) != `{"priority":"high"}` {
		t.Fatalf("unexpected filters: set=%v val=%s", req.Filters.set, req.Filters.value)
	}
	if !req.Sort.set || string(req.Sort.value) != `null` {
		t.Fatalf("unexpected sort: set=%v val=%s", req.Sort.set, req.Sort.value)
	}
}

func TestNormalizeJSONObjectAndDefault(t *testing.T) {
	if got := defaultObjectJSON(nil); string(got) != `{}` {
		t.Fatalf("defaultObjectJSON(nil) = %s", got)
	}
	if got := defaultObjectJSON([]byte(`{"a":1}`)); string(got) != `{"a":1}` {
		t.Fatalf("defaultObjectJSON = %s", got)
	}

	for _, raw := range []json.RawMessage{nil, json.RawMessage(`  `), json.RawMessage(`null`)} {
		got, err := normalizeJSONObject(raw, "filters")
		if err != nil || string(got) != `{}` {
			t.Fatalf("raw=%q -> (%s, %v)", raw, got, err)
		}
	}

	got, err := normalizeJSONObject(json.RawMessage(`  {"k":1}  `), "filters")
	if err != nil || string(got) != `{"k":1}` {
		t.Fatalf("valid = (%s, %v)", got, err)
	}

	var apiErr *httpx.APIError
	oversized := `{"x":"` + strings.Repeat("a", maxViewJSONBytes) + `"}`
	for _, bad := range []string{`[]`, `"s"`, `{invalid`, oversized} {
		if _, err := normalizeJSONObject(json.RawMessage(bad), "display"); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_JSON" {
			t.Errorf("bad len=%d err=%v, want INVALID_JSON", len(bad), err)
		}
	}
}

func TestValidViewTypes(t *testing.T) {
	for _, vt := range []string{"board", "list", "table", "timeline", "calendar", "gallery"} {
		if !validViewTypes[vt] {
			t.Errorf("expected %q valid", vt)
		}
	}
	if validViewTypes["kanban"] {
		t.Error("unexpected valid view type kanban")
	}
}

func TestHandlerRejectsInvalidUUIDParams(t *testing.T) {
	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	valid := uuid.New().String()
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"ListWorkspace bad wsId", http.MethodGet, "/workspaces/bad/views"},
		{"CreateWorkspace bad wsId", http.MethodPost, "/workspaces/bad/views"},
		{"Update bad viewId", http.MethodPatch, "/workspaces/" + valid + "/views/bad"},
		{"Delete bad viewId", http.MethodDelete, "/workspaces/" + valid + "/views/bad"},
		{"ToggleFavorite bad viewId", http.MethodPost, "/workspaces/" + valid + "/views/bad/favorite"},
		{"ListProject bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/views"},
		{"CreateProject bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/views"},
	}

	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"INVALID_ID"`) {
				t.Fatalf("expected INVALID_ID, got %s", rec.Body.String())
			}
		})
	}
}
