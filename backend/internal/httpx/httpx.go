package httpx

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
)

type ctxKey string

const RequestIDKey ctxKey = "request_id"

type APIError struct {
	Status            int            `json:"-"`
	RetryAfterSeconds int            `json:"-"`
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	Details           map[string]any `json:"details,omitempty"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func NewError(status int, code, message string) *APIError {
	return &APIError{Status: status, Code: code, Message: message}
}

func BadRequest(code, msg string) *APIError   { return NewError(http.StatusBadRequest, code, msg) }
func Unauthorized(msg string) *APIError       { return NewError(http.StatusUnauthorized, "UNAUTHORIZED", msg) }
func Forbidden(code, msg string) *APIError    { return NewError(http.StatusForbidden, code, msg) }
func NotFound(msg string) *APIError           { return NewError(http.StatusNotFound, "NOT_FOUND", msg) }
func Conflict(code, msg string) *APIError     { return NewError(http.StatusConflict, code, msg) }
func TooManyRequests(msg string) *APIError {
	return TooManyRequestsWithRetryAfter(msg, 60)
}
func TooManyRequestsWithRetryAfter(msg string, retryAfterSeconds int) *APIError {
	if retryAfterSeconds <= 0 {
		retryAfterSeconds = 60
	}
	return &APIError{
		Status:            http.StatusTooManyRequests,
		RetryAfterSeconds: retryAfterSeconds,
		Code:              "RATE_LIMITED",
		Message:           msg,
	}
}
func Internal(msg string) *APIError           { return NewError(http.StatusInternalServerError, "INTERNAL_ERROR", msg) }
func ServiceUnavailable(msg string) *APIError { return NewError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", msg) }

type ListMeta struct {
	Total  int64 `json:"total"`
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
}

// SetNoStore marks a response as non-cacheable (for sensitive auth, token, and admin data).
func SetNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

const jsonAPICSP = "default-src 'none'; frame-ancestors 'none'"

func setJSONHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if w.Header().Get("Content-Security-Policy") == "" {
		w.Header().Set("Content-Security-Policy", jsonAPICSP)
	}
}

func WriteJSON(w http.ResponseWriter, status int, data any) {
	setJSONHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func WriteList(w http.ResponseWriter, status int, data any, total int64, limit, offset int) {
	setJSONHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": data,
		"meta": ListMeta{Total: total, Limit: limit, Offset: offset},
	})
}

// HTTPErrorProvider allows lower-level packages (e.g. db) to supply structured HTTP errors without importing httpx.
type HTTPErrorProvider interface {
	HTTPStatusError() (status int, code, message string)
}

const MaxErrorBodyDrainBytes int64 = 64 << 10

// DrainBodyForEarlyError drains up to MaxErrorBodyDrainBytes from r.Body so
// keep-alive HTTP clients receive early 403/429 JSON envelopes instead of a TCP RST.
func DrainBodyForEarlyError(r *http.Request) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return
	}
	_, _ = io.CopyN(io.Discard, r.Body, MaxErrorBodyDrainBytes)
}

// WriteErrorForRequest writes an HTTP error while draining small request bodies on early
// 403/429 responses and quietly ignoring client disconnects (context.Canceled).
func WriteErrorForRequest(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || (r != nil && errors.Is(r.Context().Err(), context.Canceled)) {
		return
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusTooManyRequests) {
		DrainBodyForEarlyError(r)
	}
	WriteError(w, err)
}

func WriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.Status == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
			secs := apiErr.RetryAfterSeconds
			if secs <= 0 {
				secs = 60
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
		setJSONHeaders(w)
		w.WriteHeader(apiErr.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": apiErr})
		return
	}
	var prov HTTPErrorProvider
	if errors.As(err, &prov) {
		status, code, msg := prov.HTTPStatusError()
		setJSONHeaders(w)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": &APIError{Status: status, Code: code, Message: msg},
		})
		return
	}
	slog.Error("unhandled server error", "err", err)
	setJSONHeaders(w)
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "internal server error",
		},
	})
}

func isJSONContentType(ct string) bool {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func DecodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" && !isJSONContentType(ct) {
		return NewError(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
	}
	limited := io.LimitReader(r.Body, 2<<20) // 2 MiB JSON cap
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if dec.More() {
		return BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

func ParseUUIDParam(r *http.Request, name string) (uuid.UUID, error) {
	raw := chi.URLParam(r, name)
	u, err := id.Parse(raw)
	if err != nil {
		return uuid.Nil, BadRequest("INVALID_ID", fmt.Sprintf("invalid %s identifier", name))
	}
	return u, nil
}

func ParsePagination(r *http.Request, defaultLimit, maxLimit int) (limit, offset int) {
	limit = defaultLimit
	offset = 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, maxLimit)
		}
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	return limit, offset
}

var (
	trustedProxiesMu sync.RWMutex
	trustedProxies   []netip.Prefix
)

// ConfigureTrustedProxies sets the IP addresses and CIDRs whose X-Forwarded-For
// headers are trusted by ClientIP. Passing an empty slice disables X-Forwarded-For trust.
func ConfigureTrustedProxies(entries []string) error {
	parsed := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy CIDR %q: %w", entry, err)
			}
			// Normalize IPv4-mapped IPv6 prefixes if needed, otherwise keep masked prefix.
			addr := p.Addr().Unmap()
			if addr.Is4() && p.Addr().Is4In6() {
				bits := p.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				p = netip.PrefixFrom(addr, bits).Masked()
			} else {
				p = p.Masked()
			}
			parsed = append(parsed, p)
		} else {
			addr, err := netip.ParseAddr(entry)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy IP %q: %w", entry, err)
			}
			addr = addr.Unmap()
			parsed = append(parsed, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}

	trustedProxiesMu.Lock()
	trustedProxies = parsed
	trustedProxiesMu.Unlock()
	return nil
}

func isTrustedProxyAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	trustedProxiesMu.RLock()
	proxies := trustedProxies
	trustedProxiesMu.RUnlock()
	for _, p := range proxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(remoteAddr string) (string, netip.Addr) {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.String(), addr
	}
	return host, netip.Addr{}
}

// ClientIP returns the verified client IP address. X-Forwarded-For is consulted ONLY
// when r.RemoteAddr belongs to a configured trusted proxy CIDR; in that case it walks
// the header chain right-to-left and returns the rightmost valid untrusted IP.
func ClientIP(r *http.Request) string {
	remoteHost, remoteIP := parseRemoteAddr(r.RemoteAddr)
	if !remoteIP.IsValid() || !isTrustedProxyAddr(remoteIP) {
		return remoteHost
	}

	var hops []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				hops = append(hops, part)
			}
		}
	}
	if len(hops) == 0 {
		return remoteHost
	}

	var lastValid netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(hops[i])
		if err != nil {
			// Stop trusting further left once a malformed hop is encountered.
			break
		}
		addr = addr.Unmap()
		lastValid = addr
		if !isTrustedProxyAddr(addr) {
			return addr.String()
		}
	}
	if lastValid.IsValid() {
		return lastValid.String()
	}
	return remoteHost
}

func RequestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if reqID == "" || len(reqID) > 64 {
			reqID = id.New().String()
		}
		w.Header().Set("X-Request-ID", reqID)
		ctx := context.WithValue(r.Context(), RequestIDKey, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

func (sw *statusWriter) Flush() {
	if fl, ok := sw.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (sw *statusWriter) Unwrap() http.ResponseWriter {
	return sw.ResponseWriter
}

func (sw *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := sw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("http.Hijacker not supported")
	}
	return hj.Hijack()
}

func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		// Skip noisy liveness pings at info level.
		if r.URL.Path == "/healthz" {
			return
		}
		reqID, _ := r.Context().Value(RequestIDKey).(string)
		slog.Info("http_request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", reqID,
		)
	})
}

func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimRight(r.Header.Get("Origin"), "/")
			if origin != "" && len(allowedOrigins) > 0 && slices.Contains(allowedOrigins, origin) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Authorization, Cache-Control, Content-Type, X-Requested-With, X-Auth-Mode, Last-Event-ID, X-Bundle-Size")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// IsTrustedHTTPSForwarded reports whether r arrived over HTTPS via a configured trusted proxy.
func IsTrustedHTTPSForwarded(r *http.Request) bool {
	return isTrustedHTTPSForwarded(r)
}

func isTrustedHTTPSForwarded(r *http.Request) bool {
	if r == nil {
		return false
	}
	_, remoteIP := parseRemoteAddr(r.RemoteAddr)
	if !remoteIP.IsValid() || !isTrustedProxyAddr(remoteIP) {
		return false
	}
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if idx := strings.IndexByte(proto, ','); idx >= 0 {
		proto = strings.TrimSpace(proto[:idx])
	}
	return strings.EqualFold(proto, "https")
}

func parseOriginURL(origin string) (*url.URL, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(origin), "/")
	if trimmed == "" {
		return nil, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return nil, false
	}
	return u, true
}

// IsSameOriginOrAllowed verifies whether an Origin header matches the request Host or allowed CORS origins.
func IsSameOriginOrAllowed(origin, reqHost string, allowedOrigins []string) bool {
	if origin == "" {
		return true
	}
	trimmed := strings.TrimRight(strings.TrimSpace(origin), "/")
	if slices.Contains(allowedOrigins, trimmed) {
		return true
	}
	u, ok := parseOriginURL(trimmed)
	if !ok {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

// IsSameOriginOrAllowedRequest verifies whether an Origin header matches the request Host AND
// scheme (requiring https when the request arrived over TLS, CookieSecure is enabled, or a trusted
// reverse proxy set X-Forwarded-Proto: https), or matches an explicitly allowed CORS origin.
func IsSameOriginOrAllowedRequest(r *http.Request, origin string, allowedOrigins []string, requireHTTPS bool) bool {
	if origin == "" {
		return true
	}
	trimmed := strings.TrimRight(strings.TrimSpace(origin), "/")
	if slices.Contains(allowedOrigins, trimmed) {
		return true
	}
	if r == nil {
		return false
	}
	u, ok := parseOriginURL(trimmed)
	if !ok {
		return false
	}
	httpsTarget := requireHTTPS || r.TLS != nil || isTrustedHTTPSForwarded(r)
	if httpsTarget && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// RecovererMiddleware catches panics, emits a structured slog.Error record (captured by telemetry),
// and responds with a clean JSON 500 error including request_id.
func RecovererMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				reqID, _ := r.Context().Value(RequestIDKey).(string)
				slog.Error("http_panic_recovered",
					"panic", fmt.Sprint(rec),
					"method", r.Method,
					"path", r.URL.Path,
					"request_id", reqID,
					"stack", string(debug.Stack()),
				)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{
						"code":       "INTERNAL_ERROR",
						"message":    "internal server error",
						"request_id": reqID,
					},
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// RateLimiter is the minimal interface satisfied by *redisx.Client (with in-memory fallback).
type RateLimiter interface {
	AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error)
}

func isRateLimitExempt(method, p string) bool {
	if p == "/healthz" || p == "/readyz" {
		return true
	}
	if method != http.MethodGet {
		return false
	}
	if p == "/api/v1/agent/ws" {
		return true
	}
	return isWorkspaceSSEPath(p) || isNodeTerminalWSPath(p)
}

// isWorkspaceSSEPath matches only /api/v1/workspaces/{wsId}/events (not nested .../alerts/events).
func isWorkspaceSSEPath(p string) bool {
	const prefix = "/api/v1/workspaces/"
	const suffix = "/events"
	if !strings.HasPrefix(p, prefix) || !strings.HasSuffix(p, suffix) {
		return false
	}
	mid := p[len(prefix) : len(p)-len(suffix)]
	return mid != "" && !strings.Contains(mid, "/")
}

// isNodeTerminalWSPath matches only /api/v1/workspaces/{wsId}/nodes/{nodeId}/terminal/ws.
func isNodeTerminalWSPath(p string) bool {
	const prefix = "/api/v1/workspaces/"
	const suffix = "/terminal/ws"
	if !strings.HasPrefix(p, prefix) || !strings.HasSuffix(p, suffix) {
		return false
	}
	mid := p[len(prefix) : len(p)-len(suffix)]
	parts := strings.Split(mid, "/")
	return len(parts) == 3 && parts[0] != "" && parts[1] == "nodes" && parts[2] != ""
}

// RateLimitMiddleware applies a global per-IP fixed-window rate limit, exempting health probes and SSE/WS streams.
func RateLimitMiddleware(limiter RateLimiter, limitPerMin int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if limiter == nil || limitPerMin <= 0 {
			return next
		}
		limitHeader := strconv.FormatInt(limitPerMin, 10)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isRateLimitExempt(r.Method, r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			key := "if:rl:global:" + ClientIP(r)
			allowed, err := limiter.AllowFixedWindow(r.Context(), key, limitPerMin, time.Minute)
			w.Header().Set("X-RateLimit-Limit", limitHeader)
			if err != nil {
				// Fail open on unexpected limiter error so API stays available.
				next.ServeHTTP(w, r)
				return
			}
			if !allowed {
				w.Header().Set("Retry-After", "60")
				sysaudit.RecordFromRequest(r, sysaudit.Event{
					Level:      sysaudit.LevelSecurity,
					Category:   sysaudit.CategorySecurity,
					Action:     "security.rate_limited",
					Outcome:    sysaudit.OutcomeDenied,
					Message:    "global rate limit exceeded",
					HTTPStatus: sysaudit.IntPtr(http.StatusTooManyRequests),
				})
				DrainBodyForEarlyError(r)
				WriteError(w, TooManyRequestsWithRetryAfter("global rate limit exceeded, please retry shortly", 60))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
