package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type mockUUIDRows struct {
	ids []uuid.UUID
	idx int
}

func (r *mockUUIDRows) Close()                                       {}
func (r *mockUUIDRows) Err() error                                   { return nil }
func (r *mockUUIDRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *mockUUIDRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *mockUUIDRows) Next() bool {
	r.idx++
	return r.idx < len(r.ids)
}
func (r *mockUUIDRows) Scan(dest ...any) error {
	*(dest[0].(*uuid.UUID)) = r.ids[r.idx]
	return nil
}
func (r *mockUUIDRows) Values() ([]any, error) { return nil, nil }
func (r *mockUUIDRows) RawValues() [][]byte    { return nil }
func (r *mockUUIDRows) Conn() *pgx.Conn        { return nil }
func (r *mockUUIDRows) TypeMap() *pgtype.Map   { return nil }

type mockOwnerTx struct {
	owners   []uuid.UUID
	querySQL string
	execSQL  string
	execArgs []any
}

func (m *mockOwnerTx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	m.querySQL = sql
	return &mockUUIDRows{ids: m.owners, idx: -1}, nil
}

func (m *mockOwnerTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.execSQL = sql
	m.execArgs = args
	return pgconn.CommandTag{}, nil
}

func TestLockRemainingOwnersAndReassignWorkspaceOwner(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	owner1 := uuid.New()
	owner2 := uuid.New()
	owner3 := uuid.New()

	t.Run("last owner returns empty remaining slice", func(t *testing.T) {
		tx := &mockOwnerTx{owners: []uuid.UUID{owner1}}
		rem, err := lockRemainingOwners(ctx, tx, wsID, owner1)
		if err != nil {
			t.Fatalf("lockRemainingOwners: %v", err)
		}
		if len(rem) != 0 {
			t.Fatalf("expected 0 remaining owners, got %d", len(rem))
		}
		if !strings.Contains(tx.querySQL, "ORDER BY joined_at ASC") || !strings.Contains(tx.querySQL, "FOR UPDATE") {
			t.Fatalf("expected deterministic ORDER BY joined_at ASC ... FOR UPDATE, got: %s", tx.querySQL)
		}
	})

	t.Run("demoting or removing original owner reassigns workspaces.owner_id to earliest remaining owner", func(t *testing.T) {
		tx := &mockOwnerTx{owners: []uuid.UUID{owner1, owner2, owner3}}
		rem, err := lockRemainingOwners(ctx, tx, wsID, owner1)
		if err != nil {
			t.Fatalf("lockRemainingOwners: %v", err)
		}
		if len(rem) != 2 || rem[0] != owner2 || rem[1] != owner3 {
			t.Fatalf("expected remaining [%s, %s], got %v", owner2, owner3, rem)
		}

		if err := reassignWorkspaceOwnerIfNeeded(ctx, tx, wsID, owner1, rem[0]); err != nil {
			t.Fatalf("reassignWorkspaceOwnerIfNeeded: %v", err)
		}
		if !strings.Contains(tx.execSQL, "UPDATE workspaces") || !strings.Contains(tx.execSQL, "WHERE id = $1 AND owner_id = $2") {
			t.Fatalf("unexpected reassign SQL: %s", tx.execSQL)
		}
		if len(tx.execArgs) != 3 || tx.execArgs[0] != wsID || tx.execArgs[1] != owner1 || tx.execArgs[2] != owner2 {
			t.Fatalf("unexpected reassign args: %#v", tx.execArgs)
		}
	})
}

func TestAcceptInviteRateLimitAndPasswordCap(t *testing.T) {
	if err := validateInvitePassword("short"); err == nil {
		t.Fatal("expected error for short password")
	}
	if err := validateInvitePassword(strings.Repeat("a", 129)); err == nil {
		t.Fatal("expected error for >128 char password")
	}
	if err := validateInvitePassword(strings.Repeat("a", 128)); err != nil {
		t.Fatalf("expected 128 char password to be valid, got: %v", err)
	}

	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	h := NewHandler(nil, rdb, nil, auth.CookieConfig{}, nil)
	tokHash := auth.HashToken("tok")
	for i := int64(0); i < defaultInviteRateLimitPerMin; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/invites/tok/accept", nil)
		r.RemoteAddr = "198.51.100.30:4444"
		if err := h.checkInviteRateLimit(r, "accept_invite", tokHash); err != nil {
			t.Fatalf("accept_invite call %d unexpectedly limited: %v", i+1, err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invites/tok/accept", nil)
	req.RemoteAddr = "198.51.100.30:4444"
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("token", "tok")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	h.AcceptInvite(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on rate-limited AcceptInvite, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 AcceptInvite response")
	}
}

type mockCleanupStorage struct {
	storage.Service
	readable    bool
	delObjects  []storage.ObjectRef
	delPrefixes []storage.ObjectRef
	failFirst   bool
	failedOnce  bool
}

func (m *mockCleanupStorage) HasReadableS3() bool { return m.readable }
func (m *mockCleanupStorage) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	if m.failFirst && !m.failedOnce {
		m.failedOnce = true
		return errors.New("transient s3 error")
	}
	m.delObjects = append(m.delObjects, ref)
	return nil
}
func (m *mockCleanupStorage) DeletePrefix(_ context.Context, ref storage.ObjectRef) (int, error) {
	m.delPrefixes = append(m.delPrefixes, ref)
	return 1, nil
}

func TestBuildWorkspaceFallbackPrefixesExactNoWildcards(t *testing.T) {
	wsID := uuid.New()
	prefixes := buildWorkspaceFallbackPrefixes("prod/infoflow", "my-bkt", wsID)
	want := []string{
		"prod/infoflow/attachments/images/" + wsID.String() + "/",
		"prod/infoflow/attachments/docs/" + wsID.String() + "/",
		"prod/infoflow/attachments/models/" + wsID.String() + "/",
		"prod/infoflow/attachments/archives/" + wsID.String() + "/",
		"prod/infoflow/attachments/other/" + wsID.String() + "/",
		"prod/infoflow/compute/bundles/" + wsID.String() + "/",
		"prod/infoflow/compute/outputs/" + wsID.String() + "/",
		"prod/infoflow/logos/workspaces/" + wsID.String() + "/",
	}
	if len(prefixes) != len(want) {
		t.Fatalf("got %d prefixes, want %d: %+v", len(prefixes), len(want), prefixes)
	}
	for i, w := range want {
		if prefixes[i].Key != w || prefixes[i].Bucket != "my-bkt" || prefixes[i].Backend != storage.BackendS3 {
			t.Fatalf("prefix[%d] = %+v, want key=%q bucket=my-bkt", i, prefixes[i], w)
		}
		if strings.Contains(prefixes[i].Key, "*") {
			t.Fatalf("prefix must not contain wildcards: %q", prefixes[i].Key)
		}
	}
}

func TestCleanupWorkspaceS3RetriesAndDeduplicates(t *testing.T) {
	wsID := uuid.New()
	svc := &mockCleanupStorage{readable: true, failFirst: true}
	ref := storage.ObjectRef{Backend: storage.BackendS3, Bucket: "bkt", Key: "attachments/images/" + wsID.String() + "/2026/12/a.png"}
	pref := storage.ObjectRef{Backend: storage.BackendS3, Bucket: "bkt", Key: "compute/outputs/" + wsID.String() + "/"}

	cleanupWorkspaceS3(context.Background(), svc, wsID, []storage.ObjectRef{ref, ref}, []storage.ObjectRef{pref, pref})
	if len(svc.delObjects) != 1 || svc.delObjects[0] != ref {
		t.Fatalf("expected 1 deduplicated DeleteObject after retry, got %+v", svc.delObjects)
	}
	if len(svc.delPrefixes) != 1 || svc.delPrefixes[0] != pref {
		t.Fatalf("expected 1 deduplicated DeletePrefix, got %+v", svc.delPrefixes)
	}

	// Non-retryable ErrBucketMismatch must fail on first attempt.
	attempts := 0
	err := retryStorageOp(context.Background(), func() error {
		attempts++
		return storage.ErrBucketMismatch
	})
	if !errors.Is(err, storage.ErrBucketMismatch) || attempts != 1 {
		t.Fatalf("expected immediate stop on ErrBucketMismatch, attempts=%d err=%v", attempts, err)
	}
}

func TestInviteRateLimitIsNATAwareAndSetsRetryAfter(t *testing.T) {
	t.Setenv("INFOFLOW_INVITE_RATE_LIMIT_PER_MIN", "2")
	t.Setenv("INFOFLOW_INVITE_IP_RATE_LIMIT_PER_MIN", "10")

	rdb, err := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	h := NewHandler(nil, rdb, nil, auth.CookieConfig{}, nil)
	makeReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/invites/tok/accept", nil)
		r.RemoteAddr = "203.0.113.9:4444"
		return r
	}

	hashA := auth.HashToken("token-alpha")
	hashB := auth.HashToken("token-beta")

	for i := 0; i < 2; i++ {
		if err := h.checkInviteRateLimit(makeReq(), "accept_invite", hashA); err != nil {
			t.Fatalf("token-alpha call %d unexpectedly limited: %v", i+1, err)
		}
	}
	limitedErr := h.checkInviteRateLimit(makeReq(), "accept_invite", hashA)
	if limitedErr == nil {
		t.Fatal("expected token-alpha 3rd call to be rate limited")
	}
	rec := httptest.NewRecorder()
	httpx.WriteError(rec, limitedErr)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected Retry-After=60, got %q", rec.Header().Get("Retry-After"))
	}

	// Different invite token on the same NAT IP still succeeds.
	if err := h.checkInviteRateLimit(makeReq(), "accept_invite", hashB); err != nil {
		t.Fatalf("token-beta on same NAT IP should not be blocked by token-alpha: %v", err)
	}
}
