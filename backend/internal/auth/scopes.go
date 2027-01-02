package auth

import (
	"net/http"
	"strings"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

const (
	ScopeAll      = "*"
	ScopeRead     = "read"
	ScopeWrite    = "write"
	ScopeNodes    = "nodes"
	ScopePrinters = "printers"
	ScopeCompute  = "compute"
	ScopeAdmin    = "admin"
)

var validTokenScopes = map[string]bool{
	ScopeAll:      true,
	ScopeRead:     true,
	ScopeWrite:    true,
	ScopeNodes:    true,
	ScopePrinters: true,
	ScopeCompute:  true,
	ScopeAdmin:    true,
}

// AllowedTokenScopes returns the canonical list of valid Personal API Token scopes.
func AllowedTokenScopes() []string {
	return []string{ScopeAll, ScopeRead, ScopeWrite, ScopeNodes, ScopePrinters, ScopeCompute, ScopeAdmin}
}

// NormalizeTokenScopes validates, lowercases, and deduplicates requested PAT scopes.
// An empty list defaults to ["*"] for full backward compatibility.
func NormalizeTokenScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{ScopeAll}, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		s := strings.ToLower(strings.TrimSpace(entry))
		if s == "" {
			continue
		}
		if !validTokenScopes[s] {
			return nil, httpx.BadRequest("INVALID_SCOPE", "invalid API token scope: "+s)
		}
		if s == ScopeAll {
			return []string{ScopeAll}, nil
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return []string{ScopeAll}, nil
	}
	return out, nil
}

// HasScope reports whether principal p satisfies the required scope.
// Interactive sessions always pass. Legacy PATs with empty scopes default to full access.
func HasScope(p Principal, scope string) bool {
	if p.AuthKind != AuthPAT {
		return true
	}
	req := strings.ToLower(strings.TrimSpace(scope))
	if req == "" {
		return true
	}
	if len(p.Scopes) == 0 {
		return true
	}
	for _, s := range p.Scopes {
		cur := strings.ToLower(strings.TrimSpace(s))
		if cur == ScopeAll || cur == req {
			return true
		}
		if req == ScopeRead && cur == ScopeWrite {
			return true
		}
	}
	return false
}

// RequireScope enforces that PAT principals carry the required scope.
// Interactive sessions bypass scope checks.
func RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok {
				httpx.WriteError(w, httpx.Unauthorized("authentication required"))
				return
			}
			if !HasScope(p, scope) {
				httpx.WriteError(w, httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have required scope: "+scope))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
