package token

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestCreateTokenStructuredErrors(t *testing.T) {
	h := NewHandler(nil)
	p := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}

	do := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), p))
		rec := httptest.NewRecorder()
		h.Create(rec, req)
		return rec
	}

	// Unknown field -> BAD_REQUEST without raw Go json: unknown field text.
	rec := do(`{"name":"ci","bogus":true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("unknown field: status=%d body=%s, want 400 BAD_REQUEST", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "json: unknown field") {
		t.Fatalf("raw Go JSON error leaked: %s", rec.Body.String())
	}

	// Wrong type -> BAD_REQUEST without raw Go unmarshal text.
	rec = do(`{"name":"ci","scopes":"read"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("wrong type: status=%d body=%s, want 400 BAD_REQUEST", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "cannot unmarshal") {
		t.Fatalf("raw Go unmarshal error leaked: %s", rec.Body.String())
	}

	// Invalid scope -> INVALID_SCOPES.
	rec = do(`{"name":"ci","scopes":["read","superadmin"]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"INVALID_SCOPES"`) {
		t.Fatalf("invalid scope: status=%d body=%s, want 400 INVALID_SCOPES", rec.Code, rec.Body.String())
	}

	// Unsupported media type preserved.
	mtErr := mapTokenDecodeError(httpx.NewError(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json"))
	var apiErr *httpx.APIError
	if !errors.As(mtErr, &apiErr) || apiErr.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 preserved, got %v", mtErr)
	}
}
