package customfield

import (
	"bytes"
	"context"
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

func TestNormalizeFieldKey(t *testing.T) {
	cases := []struct {
		raw, fallback, want string
	}{
		{"", "Story Points", "story_points"},
		{" My-Field! ", "unused", "my_field"},
		{"123_rank", "", "f_123_rank"},
		{"___", "!!!", ""},
		{strings.Repeat("a", 80), "", strings.Repeat("a", 64)},
	}
	for _, tc := range cases {
		if got := normalizeFieldKey(tc.raw, tc.fallback); got != tc.want {
			t.Errorf("normalizeFieldKey(%q, %q) = %q, want %q", tc.raw, tc.fallback, got, tc.want)
		}
	}
}

func TestNormalizeAndValidateOptions(t *testing.T) {
	t.Run("non-select returns empty array", func(t *testing.T) {
		got, err := normalizeAndValidateOptions("text", json.RawMessage(`["a"]`))
		if err != nil || string(got) != `[]` {
			t.Fatalf("got (%s, %v), want ([], nil)", got, err)
		}
	})

	t.Run("string and object options deduplicate", func(t *testing.T) {
		raw := json.RawMessage(`["high", "high", {"value":"low","label":"","color":"#00ff00"}, {"value":"low","label":"Duplicate"}]`)
		got, err := normalizeAndValidateOptions("select", raw)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		var opts []SelectOption
		if err := json.Unmarshal(got, &opts); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(opts) != 2 || opts[0].Value != "high" || opts[1].Value != "low" || opts[1].Label != "low" {
			t.Fatalf("unexpected opts: %+v", opts)
		}
	})

	t.Run("invalid options fail with INVALID_OPTIONS", func(t *testing.T) {
		tooMany := make([]string, maxOptionsCount+1)
		for i := range tooMany {
			tooMany[i] = "opt"
		}
		tooManyBytes, _ := json.Marshal(tooMany)
		for _, bad := range []json.RawMessage{
			nil,
			json.RawMessage(`null`),
			json.RawMessage(`{}`),
			json.RawMessage(`[]`),
			json.RawMessage(`[""]`),
			json.RawMessage(`[123]`),
			json.RawMessage(tooManyBytes),
		} {
			var apiErr *httpx.APIError
			if _, err := normalizeAndValidateOptions("multi_select", bad); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_OPTIONS" {
				t.Errorf("bad=%s err=%v, want INVALID_OPTIONS", string(bad), err)
			}
		}
	})
}

func TestExtractOptionValues(t *testing.T) {
	objs := extractOptionValues(json.RawMessage(`[{"value":"a","label":"A"},{"value":"b","label":"B"}]`))
	if !objs["a"] || !objs["b"] || objs["c"] {
		t.Fatalf("unexpected object option map: %+v", objs)
	}
	strs := extractOptionValues(json.RawMessage(`["x","y"]`))
	if !strs["x"] || !strs["y"] || strs["z"] {
		t.Fatalf("unexpected string option map: %+v", strs)
	}
}

func TestValidateFieldValue(t *testing.T) {
	h := NewHandler(nil, nil)
	ctx := context.Background()
	wsID, projID := uuid.New(), uuid.New()
	opts := json.RawMessage(`[{"value":"a","label":"A"},{"value":"b","label":"B"}]`)

	// Null handling
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "t", FieldType: "text"}, json.RawMessage(`null`)); err != nil || string(got) != `null` {
		t.Fatalf("optional null = (%s, %v)", got, err)
	}
	var apiErr *httpx.APIError
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "t", FieldType: "text", IsRequired: true}, json.RawMessage(`null`)); !errors.As(err, &apiErr) || apiErr.Code != "REQUIRED_FIELD" {
		t.Fatalf("required null err = %v", err)
	}

	// Text
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "t", FieldType: "text"}, json.RawMessage(`"hello"`)); err != nil || string(got) != `"hello"` {
		t.Fatalf("text = (%s, %v)", got, err)
	}
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "t", FieldType: "text", IsRequired: true}, json.RawMessage(`"  "`)); !errors.As(err, &apiErr) || apiErr.Code != "REQUIRED_FIELD" {
		t.Fatalf("required blank text err = %v", err)
	}

	// Number
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "n", FieldType: "number"}, json.RawMessage(`42.5`)); err != nil || string(got) != `42.5` {
		t.Fatalf("number = (%s, %v)", got, err)
	}
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "n", FieldType: "number"}, json.RawMessage(`"42"`)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_VALUE" {
		t.Fatalf("string number err = %v", err)
	}

	// Date
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "d", FieldType: "date"}, json.RawMessage(`"2026-04-15"`)); err != nil || string(got) != `"2026-04-15"` {
		t.Fatalf("date = (%s, %v)", got, err)
	}
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "d", FieldType: "date"}, json.RawMessage(`"2026-13-01"`)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_VALUE" {
		t.Fatalf("bad date err = %v", err)
	}

	// Select / Multi-select
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "s", FieldType: "select", Options: opts}, json.RawMessage(`"a"`)); err != nil || string(got) != `"a"` {
		t.Fatalf("select = (%s, %v)", got, err)
	}
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "s", FieldType: "select", Options: opts}, json.RawMessage(`"z"`)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_VALUE" {
		t.Fatalf("bad select err = %v", err)
	}
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "m", FieldType: "multi_select", Options: opts}, json.RawMessage(`["a","a","b"]`)); err != nil || string(got) != `["a","b"]` {
		t.Fatalf("multi_select = (%s, %v)", got, err)
	}
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "m", FieldType: "multi_select", Options: opts, IsRequired: true}, json.RawMessage(`[]`)); !errors.As(err, &apiErr) || apiErr.Code != "REQUIRED_FIELD" {
		t.Fatalf("required empty multi_select err = %v", err)
	}

	// Checkbox
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "c", FieldType: "checkbox"}, json.RawMessage(`true`)); err != nil || string(got) != `true` {
		t.Fatalf("checkbox = (%s, %v)", got, err)
	}

	// URL
	if got, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "u", FieldType: "url"}, json.RawMessage(`"https://example.com/path"`)); err != nil || string(got) != `"https://example.com/path"` {
		t.Fatalf("url = (%s, %v)", got, err)
	}
	for _, badURL := range []string{`"javascript:alert(1)"`, `"ftp://example.com"`, `"https://"`, `"/relative"`} {
		if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "u", FieldType: "url"}, json.RawMessage(badURL)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_VALUE" {
			t.Errorf("badURL=%s err=%v, want INVALID_VALUE", badURL, err)
		}
	}

	// User invalid UUID (before DB lookup)
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "usr", FieldType: "user"}, json.RawMessage(`"not-a-uuid"`)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_VALUE" {
		t.Fatalf("bad user uuid err = %v", err)
	}

	// Unsupported type
	if _, err := h.validateFieldValue(ctx, wsID, projID, FieldDef{FieldKey: "x", FieldType: "bogus"}, json.RawMessage(`"v"`)); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_FIELD_TYPE" {
		t.Fatalf("bad type err = %v", err)
	}
}

func TestHasProjectReadAccess(t *testing.T) {
	viewer := auth.ProjectRoleViewer
	member := auth.ProjectRoleMember
	if !hasProjectReadAccess(auth.RoleOwner, true, nil) {
		t.Fatal("owner should access private project")
	}
	if hasProjectReadAccess(auth.RoleMember, true, nil) {
		t.Fatal("member without assignment must not access private project")
	}
	if !hasProjectReadAccess(auth.RoleMember, true, &member) {
		t.Fatal("assigned member should access private project")
	}
	if hasProjectReadAccess(auth.RoleGuest, false, nil) {
		t.Fatal("unassigned guest must not access public project")
	}
	if !hasProjectReadAccess(auth.RoleGuest, true, &viewer) {
		t.Fatal("assigned guest should access private project")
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
		{"ListDefs bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/custom-fields"},
		{"CreateDef bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/custom-fields"},
		{"UpdateDef bad fieldId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/custom-fields/bad"},
		{"DeleteDef bad fieldId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/custom-fields/bad"},
		{"GetIssueValues bad issueId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/custom-fields"},
		{"UpsertIssueValues bad issueId", http.MethodPut, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/custom-fields"},
		{"DeleteIssueValue bad fieldId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/issues/" + valid + "/custom-fields/bad"},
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
