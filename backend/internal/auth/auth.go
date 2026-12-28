package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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
)

type ctxKey string

const principalKey ctxKey = "principal"

type Principal struct {
	UserID      uuid.UUID
	Email       string
	Name        string
	AuthKind    string // "session" or "pat"
	SessionHash string // populated for session auth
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

type SessionStore struct {
	redis *redisx.Client
	ttl   time.Duration
}

func NewSessionStore(redis *redisx.Client, ttl time.Duration) *SessionStore {
	return &SessionStore{redis: redis, ttl: ttl}
}

func (s *SessionStore) Create(ctx context.Context, userID uuid.UUID, email, name string) (rawToken string, hash string, err error) {
	rawToken, hash, err = GenerateOpaqueToken("if_sess_")
	if err != nil {
		return "", "", err
	}
	payload, err := json.Marshal(SessionData{
		UserID:    userID,
		Email:     email,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		return "", "", err
	}
	sessKey := "if:sess:" + hash
	idxKey := "if:user_sess:" + userID.String()

	pipe := s.redis.RDB.TxPipeline()
	pipe.Set(ctx, sessKey, payload, s.ttl)
	pipe.SAdd(ctx, idxKey, hash)
	pipe.Expire(ctx, idxKey, s.ttl+time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", "", err
	}
	return rawToken, hash, nil
}

func (s *SessionStore) Get(ctx context.Context, hash string) (*SessionData, error) {
	val, err := s.redis.RDB.Get(ctx, "if:sess:"+hash).Result()
	if err != nil {
		return nil, err
	}
	var data SessionData
	if err := json.Unmarshal([]byte(val), &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (s *SessionStore) Revoke(ctx context.Context, userID uuid.UUID, hash string) error {
	pipe := s.redis.RDB.TxPipeline()
	pipe.Del(ctx, "if:sess:"+hash)
	if userID != uuid.Nil {
		pipe.SRem(ctx, "if:user_sess:"+userID.String(), hash)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (s *SessionStore) RevokeAll(ctx context.Context, userID uuid.UUID) error {
	idxKey := "if:user_sess:" + userID.String()
	hashes, err := s.redis.RDB.SMembers(ctx, idxKey).Result()
	if err != nil {
		return err
	}
	pipe := s.redis.RDB.TxPipeline()
	for _, h := range hashes {
		pipe.Del(ctx, "if:sess:"+h)
	}
	pipe.Del(ctx, idxKey)
	_, err = pipe.Exec(ctx)
	return err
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
	db             *pgxpool.Pool
	allowedOrigins []string
}

func NewAuthenticator(sessions *SessionStore, db *pgxpool.Pool, allowedOrigins []string) *Authenticator {
	return &Authenticator{
		sessions:       sessions,
		db:             db,
		allowedOrigins: allowedOrigins,
	}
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
			return Principal{}, false, httpx.Unauthorized("invalid or expired session")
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
		return Principal{}, true, httpx.Unauthorized("invalid or expired session")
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
		SELECT u.id, u.email, u.name, u.is_active, t.expires_at
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
	`, hash).Scan(&p.UserID, &p.Email, &p.Name, &isActive, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, httpx.Unauthorized("invalid API token")
		}
		return Principal{}, err
	}
	if !isActive {
		return Principal{}, httpx.Unauthorized("account is disabled")
	}
	if expiresAt != nil && time.Now().After(*expiresAt) {
		return Principal{}, httpx.Unauthorized("API token expired")
	}
	_, _ = a.db.Exec(ctx, "UPDATE api_tokens SET last_used_at = NOW() WHERE token_hash = $1", hash)
	p.AuthKind = AuthPAT
	return p, nil
}

func isUnsafeMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

// RequireAuth enforces valid session or PAT authentication, plus CSRF check for cookie mutations.
func (a *Authenticator) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, usedCookie, err := a.resolve(r)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if usedCookie && isUnsafeMethod(r.Method) {
			origin := r.Header.Get("Origin")
			hasHeader := strings.EqualFold(r.Header.Get("X-Requested-With"), "InfoFlow")
			if !hasHeader && !httpx.IsSameOriginOrAllowed(origin, r.Host, a.allowedOrigins) {
				httpx.WriteError(w, httpx.Forbidden("CSRF_REJECTED", "cross-site cookie request rejected"))
				return
			}
			if !hasHeader && origin == "" {
				// Require either matching Origin or X-Requested-With for cookie-authenticated mutations.
				httpx.WriteError(w, httpx.Forbidden("CSRF_REJECTED", "missing Origin or X-Requested-With header"))
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(ContextWithPrincipal(r.Context(), p)))
	})
}

// RequireSessionOnly rejects Personal API Tokens on security-sensitive account/workspace endpoints.
func RequireSessionOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		}
		if p.AuthKind != AuthCookie {
			httpx.WriteError(w, httpx.Forbidden("SESSION_REQUIRED", "this action requires an interactive session, not an API token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// OptionalAuth populates principal context if a valid credential is provided, without rejecting anonymous requests.
func (a *Authenticator) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, _, err := a.resolve(r); err == nil {
			r = r.WithContext(ContextWithPrincipal(r.Context(), p))
		}
		next.ServeHTTP(w, r)
	})
}
