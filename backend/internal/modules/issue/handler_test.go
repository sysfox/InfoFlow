package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

func TestCanMutateCommentBlocksReadOnlyGuestAndViewer(t *testing.T) {
	authorID := uuid.New()
	otherID := uuid.New()

	cases := []struct {
		name      string
		access    auth.ProjectAccess
		principal uuid.UUID
		want      bool
	}{
		{
			name: "demoted workspace guest cannot edit own comment",
			access: auth.ProjectAccess{
				WorkspaceRole: auth.RoleGuest,
				ProjectRole:   auth.ProjectRoleViewer,
				CanRead:       true,
				CanWrite:      false,
				CanAdmin:      false,
			},
			principal: authorID,
			want:      false,
		},
		{
			name: "demoted project viewer cannot edit own comment",
			access: auth.ProjectAccess{
				WorkspaceRole: auth.RoleMember,
				ProjectRole:   auth.ProjectRoleViewer,
				CanRead:       true,
				CanWrite:      false,
				CanAdmin:      false,
			},
			principal: authorID,
			want:      false,
		},
		{
			name: "member can edit own comment",
			access: auth.ProjectAccess{
				WorkspaceRole: auth.RoleMember,
				ProjectRole:   auth.ProjectRoleMember,
				CanRead:       true,
				CanWrite:      true,
				CanAdmin:      false,
			},
			principal: authorID,
			want:      true,
		},
		{
			name: "member cannot edit someone else's comment",
			access: auth.ProjectAccess{
				WorkspaceRole: auth.RoleMember,
				ProjectRole:   auth.ProjectRoleMember,
				CanRead:       true,
				CanWrite:      true,
				CanAdmin:      false,
			},
			principal: otherID,
			want:      false,
		},
		{
			name: "project admin can edit another user's comment",
			access: auth.ProjectAccess{
				WorkspaceRole: auth.RoleMember,
				ProjectRole:   auth.ProjectRoleAdmin,
				CanRead:       true,
				CanWrite:      true,
				CanAdmin:      true,
			},
			principal: otherID,
			want:      true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canMutateComment(tc.access, authorID, tc.principal); got != tc.want {
				t.Fatalf("canMutateComment() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIssueAncestorCycleSQLAndOrderedPair(t *testing.T) {
	if !strings.Contains(issueAncestorCycleSQL, "CYCLE id SET is_cycle USING path") || !strings.Contains(issueAncestorCycleSQL, "OR is_cycle") {
		t.Fatalf("issueAncestorCycleSQL must use PostgreSQL CYCLE clause, got:\n%s", issueAncestorCycleSQL)
	}
	a := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	b := uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")
	p1 := orderedUUIDPair(a, b)
	p2 := orderedUUIDPair(b, a)
	if p1[0] != a || p1[1] != b || p2[0] != a || p2[1] != b {
		t.Fatalf("expected deterministic lock ordering, got p1=%v p2=%v", p1, p2)
	}
}

func TestInvalidateProjectMetaCacheClearsKey(t *testing.T) {
	ctx := context.Background()
	rdb, err := redisx.ConnectOptional(ctx, "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	projID := uuid.New()
	key := projectMetaCacheKey(projID)
	rdb.SetJSON(ctx, key, map[string]int{"issue_count": 5}, 5*time.Minute)

	var cached map[string]int
	if !rdb.GetJSON(ctx, key, &cached) || cached["issue_count"] != 5 {
		t.Fatalf("expected cache entry to exist before invalidation")
	}

	h := NewHandler(nil, nil).WithRedis(rdb)
	h.invalidateProjectMetaCache(ctx, projID)

	if rdb.GetJSON(ctx, key, &cached) {
		t.Fatal("expected project meta cache key to be invalidated")
	}
}

func TestMoveAppendPositionAndAttachmentCleanup(t *testing.T) {
	first := PositionBetween("", "")
	second := PositionBetween(first, "")
	if second <= first {
		t.Fatalf("expected appended position %q > %q", second, first)
	}

	store, err := storage.NewLocalDiskStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}
	ctx := context.Background()
	if _, err := store.Put(ctx, "issue-att-1.txt", bytes.NewReader([]byte("hello")), 1024); err != nil {
		t.Fatalf("Put: %v", err)
	}
	deleteStoredKeys(ctx, store, []string{"issue-att-1.txt"})
	if rc, err := store.Open(ctx, "issue-att-1.txt"); err == nil {
		_ = rc.Close()
		t.Fatal("expected issue attachment to be deleted from storage")
	}
}

func TestCreateRejectsArchivedProject(t *testing.T) {
	origAccess := getProjectAccessFn
	origArchived := isProjectArchivedFn
	t.Cleanup(func() {
		getProjectAccessFn = origAccess
		isProjectArchivedFn = origArchived
	})

	wsID := uuid.New()
	projID := uuid.New()
	getProjectAccessFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (auth.ProjectAccess, error) {
		return auth.ProjectAccess{
			WorkspaceRole: auth.RoleMember,
			ProjectRole:   auth.ProjectRoleMember,
			CanRead:       true,
			CanWrite:      true,
		}, nil
	}
	isProjectArchivedFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/projects/{projId}/issues", h.Create)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/move", h.Move)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments", h.CreateComment)

	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"create issue", "/workspaces/" + wsID.String() + "/projects/" + projID.String() + "/issues", `{"title":"new task"}`},
		{"move issue", "/workspaces/" + wsID.String() + "/projects/" + projID.String() + "/issues/" + uuid.NewString() + "/move", `{"state_id":"` + uuid.NewString() + `"}`},
		{"create comment", "/workspaces/" + wsID.String() + "/projects/" + projID.String() + "/issues/" + uuid.NewString() + "/comments", `{"body":"hello"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("expected 409 for archived project, got %d: %s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response failed: %v", err)
			}
			if resp.Error.Code != "PROJECT_ARCHIVED" {
				t.Fatalf("expected error code PROJECT_ARCHIVED, got %q", resp.Error.Code)
			}
		})
	}
}

func TestCreateRejectsOverlongTitle(t *testing.T) {
	origAccess := getProjectAccessFn
	origArchived := isProjectArchivedFn
	t.Cleanup(func() {
		getProjectAccessFn = origAccess
		isProjectArchivedFn = origArchived
	})

	wsID := uuid.New()
	projID := uuid.New()
	getProjectAccessFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (auth.ProjectAccess, error) {
		return auth.ProjectAccess{
			WorkspaceRole: auth.RoleMember,
			ProjectRole:   auth.ProjectRoleMember,
			CanRead:       true,
			CanWrite:      true,
		}, nil
	}
	isProjectArchivedFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (bool, error) {
		return false, nil
	}

	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/projects/{projId}/issues", h.Create)

	body, _ := json.Marshal(map[string]any{"title": strings.Repeat("测", maxIssueTitleLen+1)})
	req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/projects/"+projID.String()+"/issues", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >%d-rune title, got %d: %s", maxIssueTitleLen, rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if resp.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected error code VALIDATION_ERROR, got %q", resp.Error.Code)
	}
}

func TestParseCSVFilter(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		allowed map[string]bool
		want    []string
		wantErr bool
	}{
		{name: "empty", raw: "   ", allowed: validPriorities, want: nil},
		{name: "single priority", raw: "urgent", allowed: validPriorities, want: []string{"urgent"}},
		{name: "multi priority with spaces and dupes", raw: " urgent , high , urgent ", allowed: validPriorities, want: []string{"urgent", "high"}},
		{name: "trailing comma ignored", raw: "high,low,", allowed: validPriorities, want: []string{"high", "low"}},
		{name: "multi state_group", raw: "backlog,started,completed", allowed: validStateGroups, want: []string{"backlog", "started", "completed"}},
		{name: "invalid element rejected", raw: "urgent,blocker", allowed: validPriorities, wantErr: true},
		{name: "invalid state_group rejected", raw: "started,archived", allowed: validStateGroups, wantErr: true},
		{name: "commas only rejected", raw: " , , ", allowed: validPriorities, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCSVFilter(tc.raw, tc.allowed, "INVALID_TEST", "bad value")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil (values=%v)", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("parseCSVFilter(%q) = %v, want %v", tc.raw, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("parseCSVFilter(%q)[%d] = %q, want %q", tc.raw, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseBoolQueryFilter(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"true", true},
		{"TRUE", true},
		{"1", true},
		{"false", false},
		{"False", false},
		{"0", false},
	} {
		got, err := parseBoolQueryFilter(tc.raw, "overdue")
		if err != nil || got != tc.want {
			t.Fatalf("parseBoolQueryFilter(%q) = (%v, %v), want (%v, nil)", tc.raw, got, err, tc.want)
		}
	}
	for _, bad := range []string{"yes", "no", "maybe", "2"} {
		if _, err := parseBoolQueryFilter(bad, "overdue"); err == nil {
			t.Fatalf("expected error for %q, got nil", bad)
		}
	}
}

func TestListValidatesMultiValueAndDueDateFilters(t *testing.T) {
	origAccess := getProjectAccessFn
	t.Cleanup(func() { getProjectAccessFn = origAccess })

	wsID := uuid.New()
	projID := uuid.New()
	getProjectAccessFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (auth.ProjectAccess, error) {
		return auth.ProjectAccess{
			WorkspaceRole: auth.RoleMember,
			ProjectRole:   auth.ProjectRoleMember,
			CanRead:       true,
			CanWrite:      true,
		}, nil
	}

	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/projects/{projId}/issues", h.List)

	cases := []struct {
		name     string
		query    string
		wantCode string
	}{
		{name: "bad element in multi priority", query: "priority=urgent,bogus", wantCode: "INVALID_PRIORITY"},
		{name: "bad element in multi state_group", query: "state_group=started,unknown", wantCode: "INVALID_STATE_GROUP"},
		{name: "bad due_before date", query: "due_before=2027-99-99", wantCode: "INVALID_DATE"},
		{name: "bad due_after date", query: "due_after=not-a-date", wantCode: "INVALID_DATE"},
		{name: "bad overdue bool", query: "overdue=maybe", wantCode: "INVALID_FILTER"},
		{name: "bad missing_due bool", query: "missing_due=yes", wantCode: "INVALID_FILTER"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := "/workspaces/" + wsID.String() + "/projects/" + projID.String() + "/issues?" + tc.query
			req := httptest.NewRequest(http.MethodGet, url, nil)
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %q, got %d: %s", tc.query, rec.Code, rec.Body.String())
			}
			var resp struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response failed: %v", err)
			}
			if resp.Error.Code != tc.wantCode {
				t.Fatalf("expected error code %q, got %q", tc.wantCode, resp.Error.Code)
			}
		})
	}
}

func TestIssueETagIfMatchPrecondition(t *testing.T) {
	id := uuid.New().String()
	t1 := time.Date(2027, 1, 2, 12, 0, 0, 123, time.UTC)
	t2 := t1.Add(time.Second)
	etag1 := httpx.WeakETag(id, t1)
	etag2 := httpx.WeakETag(id, t2)

	// No If-Match header -> allowed.
	reqNone := httptest.NewRequest(http.MethodPatch, "/issues/"+id, nil)
	if err := httpx.CheckIfMatch(reqNone, etag1); err != nil {
		t.Fatalf("expected nil without If-Match, got %v", err)
	}

	// Matching If-Match -> allowed.
	reqMatch := httptest.NewRequest(http.MethodPatch, "/issues/"+id, nil)
	reqMatch.Header.Set("If-Match", etag1)
	if err := httpx.CheckIfMatch(reqMatch, etag1); err != nil {
		t.Fatalf("expected nil on matching If-Match, got %v", err)
	}

	// Stale If-Match -> 412 PRECONDITION_FAILED.
	reqStale := httptest.NewRequest(http.MethodPatch, "/issues/"+id, nil)
	reqStale.Header.Set("If-Match", etag1)
	err := httpx.CheckIfMatch(reqStale, etag2)
	if err == nil || err.Status != http.StatusPreconditionFailed || err.Code != "PRECONDITION_FAILED" {
		t.Fatalf("expected 412 PRECONDITION_FAILED on stale If-Match, got %v", err)
	}
}
