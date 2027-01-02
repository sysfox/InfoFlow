package httpx

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// WeakETag returns a weak HTTP ETag built from the resource identifier and last update timestamp.
func WeakETag(id string, updatedAt time.Time) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", id, updatedAt.UTC().UnixNano())))
	return fmt.Sprintf(`W/"%s"`, hex.EncodeToString(sum[:8]))
}

// StrongETag returns a strong HTTP ETag built from the resource identifier and arbitrary revision/content bytes.
func StrongETag(id string, content []byte) string {
	h := sha256.New()
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write(content)
	return fmt.Sprintf(`"%s"`, hex.EncodeToString(h.Sum(nil)[:8]))
}

// SetETag sets the ETag header on the HTTP response.
func SetETag(w http.ResponseWriter, etag string) {
	if strings.TrimSpace(etag) != "" {
		w.Header().Set("ETag", etag)
	}
}

func normalizeWeak(tag string) string {
	tag = strings.TrimSpace(tag)
	if len(tag) >= 2 && (tag[:2] == "W/" || tag[:2] == "w/") {
		return tag[2:]
	}
	return tag
}

// CheckIfMatch evaluates an HTTP If-Match header against currentETag.
// When If-Match is absent it returns nil (no precondition enforced).
// When If-Match does not match currentETag it returns a 412 PRECONDITION_FAILED APIError.
func CheckIfMatch(r *http.Request, currentETag string) *APIError {
	if r == nil {
		return nil
	}
	header := strings.TrimSpace(r.Header.Get("If-Match"))
	if header == "" {
		return nil
	}
	if header == "*" {
		return nil
	}
	want := normalizeWeak(currentETag)
	for _, raw := range strings.Split(header, ",") {
		cand := strings.TrimSpace(raw)
		if cand == "*" {
			return nil
		}
		if normalizeWeak(cand) == want {
			return nil
		}
	}
	return NewError(http.StatusPreconditionFailed, "PRECONDITION_FAILED", "resource has been modified; refresh and retry")
}
