package token

import (
	"errors"
	"net/http"
	"strings"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func mapTokenDecodeError(err error) error {
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnsupportedMediaType {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, "unknown field") {
		return httpx.BadRequest("BAD_REQUEST", "request body contains unknown field")
	}
	if strings.Contains(msg, "single JSON object") {
		return httpx.BadRequest("BAD_REQUEST", "request body must be a single JSON object")
	}
	if strings.Contains(msg, "cannot unmarshal") {
		return httpx.BadRequest("BAD_REQUEST", "request body contains invalid field type")
	}
	return httpx.BadRequest("BAD_REQUEST", "invalid JSON request body")
}

func mapTokenScopeError(err error) error {
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "INVALID_SCOPE" {
		return httpx.BadRequest("INVALID_SCOPES", apiErr.Message)
	}
	return err
}
