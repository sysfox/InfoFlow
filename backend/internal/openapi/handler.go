package openapi

import (
	_ "embed"
	"net/http"
)

//go:embed spec.json
var specJSON []byte

// Spec returns a copy of the embedded OpenAPI 3.1 JSON document.
func Spec() []byte {
	out := make([]byte, len(specJSON))
	copy(out, specJSON)
	return out
}

// ServeSpec serves the embedded OpenAPI 3.1 specification as JSON.
func ServeSpec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(specJSON)
	}
}
