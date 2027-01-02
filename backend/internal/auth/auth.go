package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/argon2"
)

const (
	CookieName = "infoflow_session"
	PATPrefix  = "if_pat_"
	AuthCookie = "session"
	AuthPAT    = "pat"

	argonTime    uint32 = 2
	argonMemory  uint32 = 32 * 1024 // 32 MiB per hash, gentle on low-RAM containers
	argonThreads uint8  = 2
	argonKeyLen  uint32 = 32

	// sessionCacheMaxTTL bounds Redis session cache lifetime so disabled accounts and
	// cross-instance revocations take effect promptly without caching sessions for days.
	sessionCacheMaxTTL = 30 * time.Second
)

// ErrSessionNotFound is returned when a session token does not exist, is expired,
// or belongs to a disabled user account. Transient backend/DB errors are returned directly.
var ErrSessionNotFound = errors.New("session not found")

type ctxKey string

const principalKey ctxKey = "principal"

type Principal struct {
	UserID      uuid.UUID
	Email       string
	Name        string
	AuthKind    string   // "session" or "pat"
	SessionHash string   // populated for session auth
	TokenHash   string   // populated for PAT auth
	Scopes      []string // populated for PAT auth; empty or ["*"] means full access
}

type SessionData struct {
	UserID    uuid.UUID `json:"user_id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

func HashPassword(plain string) (string, error) {
	if len(plain) < 8 {
		return "", errors.New("password must be at least 8 characters")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(plain), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func VerifyPassword(encoded, plain string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory, iterations uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false
		}
		n, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false
		}
		switch pair[0] {
		case "m":
			memory = uint32(n)
		case "t":
			iterations = uint32(n)
		case "p":
			threads = uint8(n)
		}
	}
	if memory == 0 || iterations == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	actual := argon2.IDKey([]byte(plain), salt, iterations, memory, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(expected, actual) == 1
}

func GenerateOpaqueToken(prefix string) (raw string, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = prefix + base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashToken(raw), nil
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type sessionDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type sessionCache interface {
	IsAvailable() bool
	RecoveryEpoch() uint64
	BumpRecoveryEpoch() uint64
	GetJSONRedisOnly(ctx context.Context, key string, dst any) bool
	SetJSONRedisOnly(ctx context.Context, key string, val any, ttl time.Duration)
	DelRedisOnly(ctx context.Context, keys ...string) bool
}

type SessionStore struct {
	db    sessionDB
	cache sessionCache
	ttl   time.Duration
}

func NewSessionStore(mgr *db.Manager, rdb *redisx.Client, ttl time.Duration) *SessionStore {
	var d sessionDB
	if mgr != nil {
		d = mgr
	}
	var c sessionCache
	if rdb != nil {
		c = rdb
	}
	return &SessionStore{db: d, cache: c, ttl: ttl}
}

func sessionCacheTTL(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	if remaining > sessionCacheMaxTTL {
		return sessionCacheMaxTTL
	}
	return remaining
}

func (s *SessionStore) sessionKey(hash string) string {
	var epoch uint64
	if s.cache != nil {
		epoch = s.cache.RecoveryEpoch()
	}
	return sessionKeyForEpoch(epoch, hash)
}

func sessionKeyForEpoch(epoch uint64, hash string) string {
	return fmt.Sprintf("if:sess:v%d:%s", epoch, hash)
}

func (s *SessionStore) revokedKey(hash string) string {
	var epoch uint64
	if s.cache != nil {
		epoch = s.cache.RecoveryEpoch()
	}
	return revokedKeyForEpoch(epoch, hash)
}

func revokedKeyForEpoch(epoch uint64, hash string) string {
	return fmt.Sprintf("if:sess:rev:%d:%s", epoch, hash)
}

func (s *SessionStore) isRevoked(ctx context.Context, hash string) bool {
	if s.cache == nil || !s.cache.IsAvailable() {
		return false
	}
	var flag bool
	return s.cache.GetJSONRedisOnly(ctx, s.revokedKey(hash), &flag) && flag
}

func (s *SessionStore) Create(ctx context.Context, userID uuid.UUID, email, name string) (rawToken string, hash string, err error) {
	rawToken, hash, err = GenerateOpaqueToken("if_sess_")
	if err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(s.ttl)
	data := SessionData{
		UserID:    userID,
		Email:     email,
		Name:      name,
		CreatedAt: now,
	}

	if s.db != nil {
		if _, err := s.db.Exec(ctx, `
			INSERT INTO user_sessions (token_hash, user_id, email, name, expires_at, created_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $5, $6, $6)
		`, hash, userID, email, name, expiresAt, now); err != nil {
			return "", "", err
		}
	}

	if s.cache != nil && s.cache.IsAvailable() {
		if cacheTTL := sessionCacheTTL(s.ttl); cacheTTL > 0 {
			s.cache.SetJSONRedisOnly(ctx, s.sessionKey(hash), data, cacheTTL)
		}
	}
	return rawToken, hash, nil
}

func (s *SessionStore) Get(ctx context.Context, hash string) (*SessionData, error) {
	// 1. Fast path: Redis-only short-TTL cache (never local fallbackCache).
	if s.cache != nil && s.cache.IsAvailable() {
		if s.isRevoked(ctx, hash) {
			return nil, ErrSessionNotFound
		}
		var cached SessionData
		if s.cache.GetJSONRedisOnly(ctx, s.sessionKey(hash), &cached) && cached.UserID != uuid.Nil {
			return &cached, nil
		}
	}

	// 2. Source of truth: PostgreSQL user_sessions joined with active users.
	if s.db == nil {
		return nil, ErrSessionNotFound
	}
	var data SessionData
	var expiresAt time.Time
	err := s.db.QueryRow(ctx, `
		SELECT s.user_id, u.email, u.name, s.created_at, s.expires_at
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > NOW() AND u.is_active = TRUE
	`, hash).Scan(&data.UserID, &data.Email, &data.Name, &data.CreatedAt, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}

	// Best-effort Redis-only cache backfill capped to sessionCacheMaxTTL.
	// Re-check tombstone so a concurrent Revoke cannot be resurrected by a stale DB read.
	if s.cache != nil && s.cache.IsAvailable() {
		if s.isRevoked(ctx, hash) {
			return nil, ErrSessionNotFound
		}
		if cacheTTL := sessionCacheTTL(time.Until(expiresAt)); cacheTTL > 0 {
			s.cache.SetJSONRedisOnly(ctx, s.sessionKey(hash), data, cacheTTL)
		}
	}
	return &data, nil
}

func (s *SessionStore) Revoke(ctx context.Context, userID uuid.UUID, hash string) error {
	var dbErr error
	if s.db != nil {
		_, dbErr = s.db.Exec(ctx, "DELETE FROM user_sessions WHERE token_hash = $1", hash)
	}
	if s.cache != nil {
		if s.cache.IsAvailable() {
			s.cache.SetJSONRedisOnly(ctx, s.revokedKey(hash), true, sessionCacheMaxTTL)
		}
		if !s.cache.DelRedisOnly(ctx, s.sessionKey(hash)) {
			s.cache.BumpRecoveryEpoch()
		}
	}
	return dbErr
}

func (s *SessionStore) RevokeAll(ctx context.Context, userID uuid.UUID) error {
	if s.db == nil {
		if s.cache != nil {
			s.cache.BumpRecoveryEpoch()
		}
		return nil
	}
	rows, err := s.db.Query(ctx, "DELETE FROM user_sessions WHERE user_id = $1 RETURNING token_hash", userID)
	if err != nil {
		return err
	}
	defer rows.Close()

	var epoch uint64
	if s.cache != nil {
		epoch = s.cache.RecoveryEpoch()
	}

	var keys []string
	for rows.Next() {
		var h string
		if scanErr := rows.Scan(&h); scanErr == nil {
			if s.cache != nil && s.cache.IsAvailable() {
				s.cache.SetJSONRedisOnly(ctx, revokedKeyForEpoch(epoch, h), true, sessionCacheMaxTTL)
			}
			keys = append(keys, sessionKeyForEpoch(epoch, h))
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if s.cache != nil && len(keys) > 0 {
		if !s.cache.DelRedisOnly(ctx, keys...) {
			s.cache.BumpRecoveryEpoch()
		}
	}
	return nil
}

// StartCleanupLoop periodically purges expired rows from user_sessions.
func (s *SessionStore) StartCleanupLoop(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tag, err := s.db.Exec(ctx, "DELETE FROM user_sessions WHERE expires_at < NOW()")
			if err != nil {
				slog.Warn("expired session cleanup failed", "err", err)
			} else if tag.RowsAffected() > 0 {
				slog.Info("purged expired sessions", "count", tag.RowsAffected())
			}
		}
	}
}

type CookieConfig struct {
	Secure bool
	Domain string
	TTL    time.Duration
}

func SetSessionCookie(w http.ResponseWriter, rawToken string, cfg CookieConfig) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    rawToken,
		Path:     "/",
		Domain:   cfg.Domain,
		HttpOnly: true,
		Secure:   cfg.Secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(cfg.TTL.Seconds()),
	})
}

func ClearSessionCookie(w http.ResponseWriter, cfg CookieConfig) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		Domain:   cfg.Domain,
		HttpOnly: true,
		Secure:   cfg.Secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey).(Principal)
	return p, ok
}

func MustPrincipal(ctx context.Context) Principal {
	p, _ := PrincipalFromContext(ctx)
	return p
}

func ContextWithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey, p)
}

type Authenticator struct {
	sessions       *SessionStore
	db             *db.Manager
	allowedOrigins []string
	cookieSecure   bool
}

func NewAuthenticator(sessions *SessionStore, db *db.Manager, allowedOrigins []string) *Authenticator {
	return &Authenticator{
		sessions:       sessions,
		db:             db,
		allowedOrigins: allowedOrigins,
	}
}

// WithCookieSecure configures whether the instance serves over HTTPS (CookieSecure),
// causing cookie CSRF Origin checks to strictly reject http:// origins.
func (a *Authenticator) WithCookieSecure(secure bool) *Authenticator {
	a.cookieSecure = secure
	return a
}

func isClientCanceled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

func (a *Authenticator) resolve(r *http.Request) (Principal, bool, error) {
	// 1. Authorization: Bearer <token>
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		raw := strings.TrimSpace(authz[7:])
		if raw == "" {
			return Principal{}, false, httpx.Unauthorized("missing bearer token")
		}
		if strings.HasPrefix(raw, PATPrefix) {
			p, err := a.resolvePAT(r.Context(), raw)
			if err != nil {
				return Principal{}, false, err
			}
			return p, false, nil
		}
		hash := HashToken(raw)
		data, err := a.sessions.Get(r.Context(), hash)
		if err != nil {
			if isClientCanceled(r.Context(), err) {
				return Principal{}, false, context.Canceled
			}
			if errors.Is(err, ErrSessionNotFound) || errors.Is(err, pgx.ErrNoRows) {
				return Principal{}, false, httpx.Unauthorized("invalid or expired session")
			}
			slog.Warn("session lookup failed due to transient backend error", "err", err)
			return Principal{}, false, httpx.ServiceUnavailable("authentication service temporarily unavailable")
		}
		return Principal{
			UserID:      data.UserID,
			Email:       data.Email,
			Name:        data.Name,
			AuthKind:    AuthCookie,
			SessionHash: hash,
		}, false, nil
	}

	// 2. HttpOnly Cookie
	cookie, err := r.Cookie(CookieName)
	if err != nil || cookie.Value == "" {
		return Principal{}, true, httpx.Unauthorized("authentication required")
	}
	hash := HashToken(cookie.Value)
	data, err := a.sessions.Get(r.Context(), hash)
	if err != nil {
		if isClientCanceled(r.Context(), err) {
			return Principal{}, true, context.Canceled
		}
		if errors.Is(err, ErrSessionNotFound) || errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, true, httpx.Unauthorized("invalid or expired session")
		}
		slog.Warn("session lookup failed due to transient backend error", "err", err)
		return Principal{}, true, httpx.ServiceUnavailable("authentication service temporarily unavailable")
	}
	return Principal{
		UserID:      data.UserID,
		Email:       data.Email,
		Name:        data.Name,
		AuthKind:    AuthCookie,
		SessionHash: hash,
	}, true, nil
}

func (a *Authenticator) resolvePAT(ctx context.Context, raw string) (Principal, error) {
	hash := HashToken(raw)
	var p Principal
	var expiresAt *time.Time
	var isActive bool
	err := a.db.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.is_active, t.expires_at, COALESCE(t.scopes, ARRAY['*']::text[])
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
	`, hash).Scan(&p.UserID, &p.Email, &p.Name, &isActive, &expiresAt, &p.Scopes)
	if err != nil {
		if isClientCanceled(ctx, err) {
			return Principal{}, context.Canceled
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, httpx.Unauthorized("invalid API token")
		}
		slog.Warn("api token lookup failed due to transient backend error", "err", err)
		return Principal{}, httpx.ServiceUnavailable("authentication service temporarily unavailable")
	}
	if !isActive {
		return Principal{}, httpx.Unauthorized("account is disabled")
	}
	if expiresAt != nil && time.Now().After(*expiresAt) {
		return Principal{}, httpx.Unauthorized("API token expired")
	}
	_, _ = a.db.Exec(ctx, "UPDATE api_tokens SET last_used_at = NOW() WHERE token_hash = $1", hash)
	p.AuthKind = AuthPAT
	p.TokenHash = hash
	return p, nil
}

func isUnsafeMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

func (a *Authenticator) validateCookieCSRF(r *http.Request) error {
	if !isUnsafeMethod(r.Method) {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "InfoFlow") {
		return nil
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Require either matching Origin or X-Requested-With for cookie-authenticated mutations.
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:      sysaudit.LevelSecurity,
			Category:   sysaudit.CategorySecurity,
			Action:     "security.csrf_rejected",
			Outcome:    sysaudit.OutcomeDenied,
			Message:    "missing Origin or X-Requested-With header",
			HTTPStatus: sysaudit.IntPtr(http.StatusForbidden),
		})
		return httpx.Forbidden("CSRF_REJECTED", "missing Origin or X-Requested-With header")
	}
	if !httpx.IsSameOriginOrAllowedRequest(r, origin, a.allowedOrigins, a.cookieSecure) {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:      sysaudit.LevelSecurity,
			Category:   sysaudit.CategorySecurity,
			Action:     "security.csrf_rejected",
			Outcome:    sysaudit.OutcomeDenied,
			Message:    "cross-site cookie request rejected",
			HTTPStatus: sysaudit.IntPtr(http.StatusForbidden),
		})
		return httpx.Forbidden("CSRF_REJECTED", "cross-site cookie request rejected")
	}
	return nil
}

// RequireAuth enforces valid session or PAT authentication, plus CSRF check for cookie mutations.
func (a *Authenticator) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, usedCookie, err := a.resolve(r)
		if err != nil {
			httpx.WriteErrorForRequest(w, r, err)
			return
		}
		if usedCookie {
			if err := a.validateCookieCSRF(r); err != nil {
				httpx.WriteErrorForRequest(w, r, err)
				return
			}
		}
		if !PATAllowsRequest(p, r.Method, r.URL.Path) {
			httpx.WriteErrorForRequest(w, r, httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have the scope required for this request"))
			return
		}
		next.ServeHTTP(w, r.WithContext(ContextWithPrincipal(r.Context(), p)))
	})
}

// RequireSessionOnly rejects Personal API Tokens on security-sensitive account/workspace endpoints.
func RequireSessionOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok {
			httpx.WriteErrorForRequest(w, r, httpx.Unauthorized("authentication required"))
			return
		}
		if p.AuthKind != AuthCookie {
			var actorID *uuid.UUID
			if p.UserID != uuid.Nil {
				idCopy := p.UserID
				actorID = &idCopy
			}
			sysaudit.RecordFromRequest(r, sysaudit.Event{
				Level:       sysaudit.LevelSecurity,
				Category:    sysaudit.CategorySecurity,
				Action:      "security.session_required",
				Outcome:     sysaudit.OutcomeDenied,
				Message:     "rejected API token on session-only endpoint",
				ActorUserID: actorID,
				ActorEmail:  p.Email,
				ActorName:   p.Name,
				HTTPStatus:  sysaudit.IntPtr(http.StatusForbidden),
			})
			httpx.WriteErrorForRequest(w, r, httpx.Forbidden("SESSION_REQUIRED", "this action requires an interactive session, not an API token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// OptionalAuth populates principal context if a valid credential is provided, without rejecting anonymous requests.
// When an unsafe method carries a session cookie (and no Bearer header), CSRF Origin/X-Requested-With validation
// is enforced even if session resolution hits a transient backend error.
func (a *Authenticator) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, usedCookie, err := a.resolve(r)
		if usedCookie {
			if c, cErr := r.Cookie(CookieName); cErr == nil && c.Value != "" {
				if csrfErr := a.validateCookieCSRF(r); csrfErr != nil {
					httpx.WriteErrorForRequest(w, r, csrfErr)
					return
				}
			}
		}
		if err == nil {
			if !PATAllowsRequest(p, r.Method, r.URL.Path) {
				httpx.WriteErrorForRequest(w, r, httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have the scope required for this request"))
				return
			}
			r = r.WithContext(ContextWithPrincipal(r.Context(), p))
		}
		next.ServeHTTP(w, r)
	})
}
