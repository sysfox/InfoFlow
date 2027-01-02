package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("s3cr3t-passphrase")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("expected argon2id hash prefix, got %q", hash)
	}
	if !VerifyPassword(hash, "s3cr3t-passphrase") {
		t.Fatal("expected password verification to succeed")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("expected password verification to fail for wrong password")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error for short password")
	}
}

func TestGenerateOpaqueToken(t *testing.T) {
	raw1, hash1, err := GenerateOpaqueToken(PATPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken: %v", err)
	}
	raw2, hash2, err := GenerateOpaqueToken(PATPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken 2: %v", err)
	}
	if !strings.HasPrefix(raw1, PATPrefix) {
		t.Fatalf("expected prefix %q, got %q", PATPrefix, raw1)
	}
	if raw1 == raw2 || hash1 == hash2 {
		t.Fatal("expected unique tokens")
	}
	if HashToken(raw1) != hash1 {
		t.Fatal("HashToken mismatch")
	}
}

type fakeSessionRow struct {
	data      SessionData
	expiresAt time.Time
	active    bool
	found     bool
}

type fakeSessionDB struct {
	sessions map[string]fakeSessionRow
	lastSQL  string
	queryErr error
}

func (f *fakeSessionDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.lastSQL = sql
	if f.queryErr != nil {
		err := f.queryErr
		return stubRow{scan: func(...any) error { return err }}
	}
	hash, _ := args[0].(string)
	row, ok := f.sessions[hash]
	if !ok || !row.found || !row.active || !row.expiresAt.After(time.Now()) {
		return stubRow{scan: func(...any) error { return pgx.ErrNoRows }}
	}
	return stubRow{scan: func(dest ...any) error {
		*(dest[0].(*uuid.UUID)) = row.data.UserID
		*(dest[1].(*string)) = row.data.Email
		*(dest[2].(*string)) = row.data.Name
		*(dest[3].(*time.Time)) = row.data.CreatedAt
		*(dest[4].(*time.Time)) = row.expiresAt
		return nil
	}}
}

func (f *fakeSessionDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.lastSQL = sql
	uid, _ := args[0].(uuid.UUID)
	var deleted []string
	for h, row := range f.sessions {
		if row.data.UserID == uid {
			deleted = append(deleted, h)
			delete(f.sessions, h)
		}
	}
	return &stringSliceRows{items: deleted, idx: -1}, nil
}

func (f *fakeSessionDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.lastSQL = sql
	if strings.Contains(strings.ToUpper(sql), "INSERT INTO USER_SESSIONS") {
		hash := args[0].(string)
		f.sessions[hash] = fakeSessionRow{
			data: SessionData{
				UserID:    args[1].(uuid.UUID),
				Email:     args[2].(string),
				Name:      args[3].(string),
				CreatedAt: args[5].(time.Time),
			},
			expiresAt: args[4].(time.Time),
			active:    true,
			found:     true,
		}
	} else if strings.Contains(strings.ToUpper(sql), "DELETE FROM USER_SESSIONS") {
		hash := args[0].(string)
		delete(f.sessions, hash)
	}
	return pgconn.CommandTag{}, nil
}

type stringSliceRows struct {
	items []string
	idx   int
}

func (r *stringSliceRows) Close()                                       {}
func (r *stringSliceRows) Err() error                                   { return nil }
func (r *stringSliceRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *stringSliceRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *stringSliceRows) Next() bool {
	r.idx++
	return r.idx < len(r.items)
}
func (r *stringSliceRows) Scan(dest ...any) error {
	*(dest[0].(*string)) = r.items[r.idx]
	return nil
}
func (r *stringSliceRows) Values() ([]any, error) { return nil, nil }
func (r *stringSliceRows) RawValues() [][]byte    { return nil }
func (r *stringSliceRows) Conn() *pgx.Conn        { return nil }
func (r *stringSliceRows) TypeMap() *pgtype.Map   { return nil }

type fakeRedisCache struct {
	available bool
	epoch     atomic.Uint64
	store     map[string][]byte
	lastTTL   time.Duration
}

func (c *fakeRedisCache) IsAvailable() bool         { return c.available }
func (c *fakeRedisCache) RecoveryEpoch() uint64     { return c.epoch.Load() }
func (c *fakeRedisCache) BumpRecoveryEpoch() uint64 { return c.epoch.Add(1) }

func (c *fakeRedisCache) GetJSONRedisOnly(_ context.Context, key string, dst any) bool {
	if !c.available {
		return false
	}
	raw, ok := c.store[key]
	if !ok {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

func (c *fakeRedisCache) SetJSONRedisOnly(_ context.Context, key string, val any, ttl time.Duration) {
	if !c.available || ttl <= 0 {
		return
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return
	}
	c.lastTTL = ttl
	c.store[key] = raw
}

func (c *fakeRedisCache) DelRedisOnly(_ context.Context, keys ...string) bool {
	if !c.available {
		return false
	}
	for _, k := range keys {
		delete(c.store, k)
	}
	return true
}

func TestSessionStoreRejectsDisabledUserAndReturns401(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	store := &SessionStore{db: fdb, ttl: 7 * 24 * time.Hour}

	raw, hash, err := store.Create(ctx, uid, "user@example.com", "User")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	// Active user resolves cleanly.
	got, err := store.Get(ctx, hash)
	if err != nil || got.UserID != uid {
		t.Fatalf("expected active session to resolve, got=%+v err=%v", got, err)
	}
	lowerSQL := strings.ToLower(fdb.lastSQL)
	if !strings.Contains(lowerSQL, "join users") || !strings.Contains(lowerSQL, "is_active = true") {
		t.Fatalf("expected SessionStore.Get query to join users and enforce is_active = TRUE, got: %s", fdb.lastSQL)
	}

	// Disable the user account -> active session must immediately fail with 401.
	row := fdb.sessions[hash]
	row.active = false
	fdb.sessions[hash] = row

	authenticator := NewAuthenticator(store, nil, nil)
	protected := authenticator.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Cookie auth rejected with 401.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for disabled user cookie session, got %d", rec.Code)
	}

	// Bearer session auth rejected with 401.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req2.Header.Set("Authorization", "Bearer "+raw)
	rec2 := httptest.NewRecorder()
	protected.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for disabled user bearer session, got %d", rec2.Code)
	}
}

func TestSessionRevokedDuringRedisOutageNotResurrectedAfterRecovery(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	rc := &fakeRedisCache{available: true, store: make(map[string][]byte)}
	store := &SessionStore{db: fdb, cache: rc, ttl: 7 * 24 * time.Hour}

	_, hash, err := store.Create(ctx, uid, "alice@example.com", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rc.lastTTL != sessionCacheMaxTTL {
		t.Fatalf("expected Redis session cache TTL capped at %v, got %v", sessionCacheMaxTTL, rc.lastTTL)
	}

	// Confirm initial hit from Redis.
	if _, err := store.Get(ctx, hash); err != nil {
		t.Fatalf("expected cached session hit: %v", err)
	}

	// Simulate Redis outage while the stale key remains inside Redis memory.
	rc.available = false
	if err := store.Revoke(ctx, uid, hash); err != nil {
		t.Fatalf("Revoke during outage: %v", err)
	}

	// Simulate Redis recovering with the old pre-outage entry STILL present in Redis.
	rc.available = true
	if len(rc.store) == 0 {
		t.Fatal("test precondition failed: stale Redis key should still be present in simulated Redis")
	}

	if _, err := store.Get(ctx, hash); err == nil {
		t.Fatal("revoked session was resurrected after Redis recovery!")
	}
}

func TestSessionRevokeAllDuringRedisOutageNotResurrected(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	rc := &fakeRedisCache{available: true, store: make(map[string][]byte)}
	store := &SessionStore{db: fdb, cache: rc, ttl: 24 * time.Hour}

	_, h1, err := store.Create(ctx, uid, "bob@example.com", "Bob")
	if err != nil {
		t.Fatalf("Create 1: %v", err)
	}
	_, h2, err := store.Create(ctx, uid, "bob@example.com", "Bob")
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}

	// Outage during RevokeAll (e.g. ChangePassword).
	rc.available = false
	if err := store.RevokeAll(ctx, uid); err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}

	// Redis comes back with stale keys still intact.
	rc.available = true
	if _, err := store.Get(ctx, h1); err == nil {
		t.Fatal("session 1 was resurrected after RevokeAll during outage")
	}
	if _, err := store.Get(ctx, h2); err == nil {
		t.Fatal("session 2 was resurrected after RevokeAll during outage")
	}
}

func TestOptionalAuthEnforcesCookieCSRFAndSchemeCheck(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	store := &SessionStore{db: fdb, ttl: time.Hour}

	raw, _, err := store.Create(ctx, uid, "alice@example.com", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	authenticator := NewAuthenticator(store, nil, nil).WithCookieSecure(true)
	called := false
	h := authenticator.OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	// 1. Cross-site cookie POST to OptionalAuth endpoint (e.g., /auth/logout or /invites/{tok}/accept) rejected with 403.
	req1 := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/v1/auth/logout", nil)
	req1.Host = "app.example.com"
	req1.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	req1.Header.Set("Origin", "https://evil.example.net")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden || called {
		t.Fatalf("expected 403 CSRF rejection on cross-site OptionalAuth cookie POST, got status=%d called=%v", rec1.Code, called)
	}

	// 2. Downgraded http:// Origin on cookieSecure=true rejected with 403.
	req2 := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/v1/auth/logout", nil)
	req2.Host = "app.example.com"
	req2.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	req2.Header.Set("Origin", "http://app.example.com")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden || called {
		t.Fatalf("expected 403 for downgraded http:// origin, got status=%d called=%v", rec2.Code, called)
	}

	// 3. Missing Origin and missing X-Requested-With on cookie POST rejected with 403.
	req3 := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/v1/auth/logout", nil)
	req3.Host = "app.example.com"
	req3.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden || called {
		t.Fatalf("expected 403 for missing Origin/X-Requested-With, got status=%d called=%v", rec3.Code, called)
	}

	// 4. Matching https:// Origin passes.
	req4 := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/v1/auth/logout", nil)
	req4.Host = "app.example.com"
	req4.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	req4.Header.Set("Origin", "https://app.example.com")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusNoContent || !called {
		t.Fatalf("expected 204 for same-origin https cookie POST, got status=%d called=%v", rec4.Code, called)
	}

	// 5. Anonymous POST without cookie (e.g., anonymous invite acceptance) passes through.
	called = false
	req5 := httptest.NewRequest(http.MethodPost, "https://app.example.com/api/v1/invites/abc/accept", nil)
	req5.Host = "app.example.com"
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusNoContent || !called {
		t.Fatalf("expected 204 for anonymous OptionalAuth POST, got status=%d called=%v", rec5.Code, called)
	}
}

func TestSessionSurvivesRedisRestartAndFlush(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	rc := &fakeRedisCache{available: true, store: make(map[string][]byte)}
	store := &SessionStore{db: fdb, cache: rc, ttl: 7 * 24 * time.Hour}

	raw, hash, err := store.Create(ctx, uid, "alice@example.com", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Simulate Redis restart with flushed memory.
	rc.available = false
	rc.store = make(map[string][]byte)
	rc.BumpRecoveryEpoch()

	// During outage, session resolves seamlessly from PostgreSQL.
	got, err := store.Get(ctx, hash)
	if err != nil || got.UserID != uid {
		t.Fatalf("expected session to survive Redis outage, got=%+v err=%v", got, err)
	}

	// Redis comes back empty -> request succeeds via PG and backfills Redis.
	rc.available = true
	authenticator := NewAuthenticator(store, nil, nil)
	protected := authenticator.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after Redis restart/flush, got %d", rec.Code)
	}
	if _, ok := rc.store[store.sessionKey(hash)]; !ok {
		t.Fatalf("expected Redis cache to be backfilled for key %q", store.sessionKey(hash))
	}
}

func TestAuthenticatorReturns503OnTransientDBError(t *testing.T) {
	ctx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	rc := &fakeRedisCache{available: false, store: make(map[string][]byte)}
	store := &SessionStore{db: fdb, cache: rc, ttl: 7 * 24 * time.Hour}

	raw, hash, err := store.Create(ctx, uid, "alice@example.com", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	authenticator := NewAuthenticator(store, nil, nil)
	protected := authenticator.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Transient DB error must yield 503 (never 401) for both Cookie and Bearer session auth.
	fdb.queryErr = errors.New("connection refused")
	if _, err := store.Get(ctx, hash); errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected transient DB error not to wrap ErrSessionNotFound, got: %v", err)
	}

	cookieReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	cookieReq.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	cookieRec := httptest.NewRecorder()
	protected.ServeHTTP(cookieRec, cookieReq)
	if cookieRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for cookie auth on transient DB error, got %d", cookieRec.Code)
	}

	bearerReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+raw)
	bearerRec := httptest.NewRecorder()
	protected.ServeHTTP(bearerRec, bearerReq)
	if bearerRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for bearer auth on transient DB error, got %d", bearerRec.Code)
	}

	// 2. Missing/expired session (pgx.ErrNoRows) must still return 401.
	fdb.queryErr = nil
	delete(fdb.sessions, hash)
	if _, err := store.Get(ctx, hash); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing session, got: %v", err)
	}
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	missingReq.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	missingRec := httptest.NewRecorder()
	protected.ServeHTTP(missingRec, missingReq)
	if missingRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing session, got %d", missingRec.Code)
	}
}

func TestRequireAuthContextCanceledReturnsQuietly(t *testing.T) {
	baseCtx := context.Background()
	uid := uuid.New()
	fdb := &fakeSessionDB{sessions: make(map[string]fakeSessionRow)}
	store := &SessionStore{db: fdb, ttl: time.Hour}
	raw, _, err := store.Create(baseCtx, uid, "sse@example.com", "SSE User")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}

	authenticator := NewAuthenticator(store, nil, nil)
	nextCalled := false
	protected := authenticator.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	}))

	fdb.queryErr = context.Canceled
	canceledCtx, cancel := context.WithCancel(baseCtx)
	cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws/events", nil).WithContext(canceledCtx)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: raw})
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)

	if nextCalled {
		t.Fatal("expected next handler not to be called when session lookup was canceled")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("expected empty body (no 503/500 error JSON) on context.Canceled, got %q", rec.Body.String())
	}
}
