package whiteboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestValidateScene(t *testing.T) {
	for _, in := range []string{"", "   ", "null", " null "} {
		out, err := validateScene(json.RawMessage(in))
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", in, err)
		}
		if string(out) != "{}" {
			t.Fatalf("got %s, want {}", out)
		}
	}

	out, err := validateScene(json.RawMessage(`  {"elements":[]}  `))
	if err != nil || string(out) != `{"elements":[]}` {
		t.Fatalf("valid scene = (%s, %v)", out, err)
	}

	bad := []string{`[]`, `"hello"`, `123`, `{bad`, `{} {}`}
	for _, in := range bad {
		if _, err := validateScene(json.RawMessage(in)); err == nil {
			t.Fatalf("expected error for scene %q", in)
		}
	}

	oversized := json.RawMessage(`{"x":"` + strings.Repeat("a", maxSceneBytes) + `"}`)
	_, err = validateScene(oversized)
	apiErr, ok := err.(*httpx.APIError)
	if !ok || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "SCENE_TOO_LARGE" {
		t.Fatalf("expected 413 SCENE_TOO_LARGE, got %T: %v", err, err)
	}
}

func TestValidateThumbnailURL(t *testing.T) {
	good := []string{
		"",
		"   ",
		"https://example.com/thumb.png",
		"http://localhost:8080/thumb.jpg",
		"/api/v1/workspaces/1/attachments/2",
		"data:image/png;base64,iVBORw0KGgo=",
		"data:image/jpeg;base64,/9j/4AAQ=",
		"data:image/webp;base64,UklGR=",
	}
	for _, in := range good {
		if _, err := validateThumbnailURL(in); err != nil {
			t.Fatalf("unexpected error for %q: %v", in, err)
		}
	}

	bad := []string{
		"javascript:alert(1)",
		"data:image/svg+xml;base64,PHN2Zz4=",
		"data:text/html,<script>alert(1)</script>",
		"//evil.example/thumb.png",
		"ftp://example.com/thumb.png",
		"https://example.com/" + strings.Repeat("a", 2048),
		"data:image/png;base64," + strings.Repeat("A", maxThumbnailBytes),
	}
	for _, in := range bad {
		if _, err := validateThumbnailURL(in); err == nil {
			t.Fatalf("expected error for thumbnail %q", in[:min(len(in), 40)])
		}
	}
}

func TestOptionalUUIDUnmarshalJSON(t *testing.T) {
	var o optionalUUID
	if o.set {
		t.Fatal("zero value must not be set")
	}

	if err := json.Unmarshal([]byte(`null`), &o); err != nil || !o.set || o.value != nil {
		t.Fatalf("null = (%+v, %v)", o, err)
	}

	o = optionalUUID{}
	if err := json.Unmarshal([]byte(`"   "`), &o); err != nil || !o.set || o.value != nil {
		t.Fatalf("blank = (%+v, %v)", o, err)
	}

	uid := uuid.New()
	o = optionalUUID{}
	if err := json.Unmarshal([]byte(`"`+uid.String()+`"`), &o); err != nil || !o.set || o.value == nil || *o.value != uid {
		t.Fatalf("valid uuid = (%+v, %v)", o, err)
	}

	for _, bad := range []string{`"not-a-uuid"`, `123`, `{}`} {
		o = optionalUUID{}
		if err := json.Unmarshal([]byte(bad), &o); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}

func TestDecodeLargeJSON(t *testing.T) {
	var req createRequest
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"title":"Board","scene":{"a":1}}`))
	if err := decodeLargeJSON(r, &req); err != nil {
		t.Fatalf("valid decode failed: %v", err)
	}
	if req.Title != "Board" || string(req.Scene) != `{"a":1}` {
		t.Fatalf("unexpected decoded request: %+v", req)
	}

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"title":"Board","unknown":true}`))
	if err := decodeLargeJSON(r, &req); err == nil {
		t.Fatal("expected error for unknown field")
	}

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"title":"A"}{"title":"B"}`))
	if err := decodeLargeJSON(r, &req); err == nil {
		t.Fatal("expected error for trailing JSON object")
	}

	big := `{"title":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(big))
	err := decodeLargeJSON(r, &req)
	apiErr, ok := err.(*httpx.APIError)
	if !ok || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "PAYLOAD_TOO_LARGE" {
		t.Fatalf("expected 413 PAYLOAD_TOO_LARGE, got %T: %v", err, err)
	}
}

func TestItoa(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want string
	}{
		{1, "1"},
		{9, "9"},
		{10, "10"},
		{42, "42"},
	} {
		if got := itoa(tc.in); got != tc.want {
			t.Fatalf("itoa(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
