package auth

import (
	"net/http"
	"strings"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

// RequiredDomainScope maps an API request path to the PAT domain scope that gates it.
// It returns "" for paths that are only gated by the method-level read/write scope.
//
//	/admin/*                                   -> admin
//	/workspaces/{id}/nodes/*                   -> nodes
//	/workspaces/{id}/printers/*, /slicer/*     -> printers
//	/workspaces/{id}/compute/*                 -> compute
//
// The MCP endpoint (/mcp) is intentionally not classified here: its scopes are enforced
// per tool because it multiplexes read and write tools of several domains.
func RequiredDomainScope(urlPath string) string {
	segs := splitAPIPath(urlPath)
	if len(segs) == 0 {
		return ""
	}
	switch segs[0] {
	case "admin":
		return ScopeAdmin
	case "workspaces":
		if len(segs) < 3 {
			return ""
		}
		switch segs[2] {
		case "nodes":
			return ScopeNodes
		case "printers", "slicer":
			return ScopePrinters
		case "compute":
			return ScopeCompute
		}
	}
	return ""
}

// IsMCPPath reports whether urlPath addresses the MCP endpoint.
func IsMCPPath(urlPath string) bool {
	segs := splitAPIPath(urlPath)
	return len(segs) > 0 && segs[0] == "mcp"
}

func splitAPIPath(urlPath string) []string {
	p := strings.ToLower(urlPath)
	if i := strings.Index(p, "/api/v1/"); i >= 0 {
		p = p[i+len("/api/v1/"):]
	} else if strings.HasSuffix(p, "/api/v1") {
		p = ""
	}
	raw := strings.Split(p, "/")
	segs := make([]string, 0, len(raw))
	for _, s := range raw {
		if s != "" {
			segs = append(segs, s)
		}
	}
	return segs
}

// MethodScope returns the base scope required for an HTTP method:
// read for safe methods, write for everything that may mutate state.
func MethodScope(method string) string {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return ScopeRead
	default:
		return ScopeWrite
	}
}

// PATAllowsRequest reports whether principal p may perform the request.
// Interactive sessions and wildcard/legacy PATs always pass. Otherwise a PAT needs
// the domain scope for domain-gated paths (nodes, printers, slicer, compute, admin),
// or the method-level read/write scope for everything else. /auth/me is allowed
// for any valid PAT so clients can introspect their own identity.
func PATAllowsRequest(p Principal, method, urlPath string) bool {
	if p.AuthKind != AuthPAT {
		return true
	}
	if IsMCPPath(urlPath) {
		// Per-tool scope enforcement happens inside the MCP handler; here a PAT must
		// carry at least one scope that can reach any MCP tool.
		return HasScope(p, ScopeRead) || HasScope(p, ScopeCompute)
	}
	if domain := RequiredDomainScope(urlPath); domain != "" {
		return HasScope(p, domain)
	}
	segs := splitAPIPath(urlPath)
	if len(segs) == 2 && segs[0] == "auth" && segs[1] == "me" && MethodScope(method) == ScopeRead {
		return true
	}
	return HasScope(p, MethodScope(method))
}

// RequirePATRequestScope rejects PAT principals lacking the scope implied by the request
// method and path. Interactive sessions pass through unchanged.
func RequirePATRequestScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if ok && !PATAllowsRequest(p, r.Method, r.URL.Path) {
			httpx.WriteErrorForRequest(w, r, httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have the scope required for this request"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
