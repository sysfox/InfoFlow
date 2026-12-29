package issue

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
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
