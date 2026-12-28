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
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/id"
)

type ctxKey string

const RequestIDKey ctxKey = "request_id"

type APIError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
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
func TooManyRequests(msg string) *APIError    { return NewError(http.StatusTooManyRequests, "RATE_LIMITED", msg) }
func Internal(msg string) *APIError           { return NewError(http.StatusInternalServerError, "INTERNAL_ERROR", msg) }
func ServiceUnavailable(msg string) *APIError { return NewError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", msg) }

type ListMeta struct {
	Total  int64 `json:"total"`
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
}

func WriteJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func WriteList(w http.ResponseWriter, status int, data any, total int64, limit, offset int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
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

func WriteError(w http.ResponseWriter, err error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(apiErr.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": apiErr})
		return
	}
	var prov HTTPErrorProvider
	if errors.As(err, &prov) {
		status, code, msg := prov.HTTPStatusError()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": &APIError{Status: status, Code: code, Message: msg},
		})
		return
	}
	slog.Error("unhandled server error", "err", err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "internal server error",
		},
	})
}

func DecodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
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

func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Authorization, Content-Type, X-Requested-With, X-Auth-Mode, Last-Event-ID")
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

// IsSameOriginOrAllowed verifies whether an Origin header matches the request Host or allowed CORS origins.
func IsSameOriginOrAllowed(origin, reqHost string, allowedOrigins []string) bool {
	if origin == "" {
		return true
	}
	trimmed := strings.TrimRight(origin, "/")
	if slices.Contains(allowedOrigins, trimmed) {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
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

// RateLimitMiddleware applies a global per-IP fixed-window rate limit, exempting health probes and SSE streams.
func RateLimitMiddleware(limiter RateLimiter, limitPerMin int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if limiter == nil || limitPerMin <= 0 {
			return next
		}
		limitHeader := strconv.FormatInt(limitPerMin, 10)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			if p == "/healthz" || p == "/readyz" || strings.HasSuffix(p, "/events") || p == "/api/v1/agent/ws" || strings.HasSuffix(p, "/terminal/ws") {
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
				WriteError(w, TooManyRequests("global rate limit exceeded, please retry shortly"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
