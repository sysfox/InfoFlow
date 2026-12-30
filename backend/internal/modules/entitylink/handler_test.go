package entitylink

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

func TestNormalizeMetadata(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage(`  `), json.RawMessage(`null`)} {
		got, err := normalizeMetadata(raw)
		if err != nil || string(got) != `{}` {
			t.Fatalf("raw=%q -> (%s, %v), want ({}, nil)", raw, got, err)
		}
	}

	got, err := normalizeMetadata(json.RawMessage(`  {"k":"v"}  `))
	if err != nil || string(got) != `{"k":"v"}` {
		t.Fatalf("valid object = (%s, %v)", got, err)
	}

	var apiErr *httpx.APIError
	oversized := `{"a":"` + strings.Repeat("x", maxMetadataBytes) + `"}`
	for _, bad := range []string{`[]`, `"str"`, `{bad`, oversized} {
		if _, err := normalizeMetadata(json.RawMessage(bad)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_METADATA" {
			t.Errorf("bad len=%d err=%v, want INVALID_METADATA", len(bad), err)
		}
	}
}

func TestTruncateRunesAndMapToSlice(t *testing.T) {
	if got := truncateRunes("hello", 10); got != "hello" {
		t.Fatalf("got %q", got)
	}
	if got := truncateRunes("你好世界测试", 4); got != "你好世界" {
		t.Fatalf("got %q, want 你好世界", got)
	}

	a, b := uuid.New(), uuid.New()
	m := map[uuid.UUID]struct{}{a: {}, b: {}}
	out := mapToSlice(m)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2", len(out))
	}
}

func TestHandlerValidationGuards(t *testing.T) {
	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	valid := uuid.New().String()
	cases := []struct {
		name     string
		method   string
		path     string
		wantCode string
	}{
		{"List bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/issues/" + valid + "/entity-links", "INVALID_ID"},
		{"Create bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/entity-links", "INVALID_ID"},
		{"Delete bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/issues/" + valid + "/entity-links/" + valid, "INVALID_ID"},
		{"ListIssuesByEntity bad wsId", http.MethodGet, "/workspaces/bad/entities/page/" + valid + "/issues", "INVALID_ID"},
		{"ListIssuesByEntity invalid entityType", http.MethodGet, "/workspaces/" + valid + "/entities/unknown/" + valid + "/issues", "INVALID_ENTITY_TYPE"},
		{"ListIssuesByEntity bad entityId", http.MethodGet, "/workspaces/" + valid + "/entities/page/bad/issues", "INVALID_ID"},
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
			if !strings.Contains(rec.Body.String(), `"`+tc.wantCode+`"`) {
				t.Fatalf("expected %s, got %s", tc.wantCode, rec.Body.String())
			}
		})
	}
}
