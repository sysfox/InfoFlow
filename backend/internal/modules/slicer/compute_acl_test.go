package slicer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestAuthorizeComputeNodeMember(t *testing.T) {
	orig := isComputeNodeMemberFn
	t.Cleanup(func() { isComputeNodeMemberFn = orig })

	wsID, nodeID, userID := uuid.New(), uuid.New(), uuid.New()
	h := &Handler{}

	calls := 0
	granted := false
	var memberErr error
	isComputeNodeMemberFn = func(_ context.Context, _ *db.Manager, gotWS, gotNode, gotUser uuid.UUID) (bool, error) {
		calls++
		if gotWS != wsID || gotNode != nodeID || gotUser != userID {
			t.Fatalf("unexpected lookup args %v %v %v", gotWS, gotNode, gotUser)
		}
		return granted, memberErr
	}

	statusOf := func(err error) int {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) {
			return apiErr.Status
		}
		return 0
	}

	// Managers bypass the member table.
	for _, role := range []string{auth.RoleOwner, auth.RoleAdmin} {
		if err := h.authorizeComputeNodeMember(context.Background(), role, wsID, nodeID, userID); err != nil {
			t.Fatalf("%s should pass: %v", role, err)
		}
	}
	if calls != 0 {
		t.Fatalf("managers must not hit compute_node_members, got %d calls", calls)
	}

	// Member without grant is forbidden.
	err := h.authorizeComputeNodeMember(context.Background(), auth.RoleMember, wsID, nodeID, userID)
	if statusOf(err) != http.StatusForbidden {
		t.Fatalf("ungranted member: got %v, want 403", err)
	}

	// Member with grant passes.
	granted = true
	if err := h.authorizeComputeNodeMember(context.Background(), auth.RoleMember, wsID, nodeID, userID); err != nil {
		t.Fatalf("granted member should pass: %v", err)
	}

	// Lookup errors fail closed.
	memberErr = errors.New("db down")
	if err := h.authorizeComputeNodeMember(context.Background(), auth.RoleMember, wsID, nodeID, userID); err == nil {
		t.Fatal("lookup error must propagate")
	}

	// Guests and unknown roles are always rejected without a lookup.
	calls = 0
	memberErr = nil
	for _, role := range []string{auth.RoleGuest, ""} {
		err := h.authorizeComputeNodeMember(context.Background(), role, wsID, nodeID, userID)
		if statusOf(err) != http.StatusForbidden {
			t.Fatalf("role %q: got %v, want 403", role, err)
		}
	}
	if calls != 0 {
		t.Fatalf("guests must not reach member lookup, got %d calls", calls)
	}
}

func TestListComputeSlicerNodesSQLEnforcesMemberACL(t *testing.T) {
	for _, want := range []string{
		"FROM node_workspace_bindings b",
		"b.enabled = TRUE",
		"$2::boolean OR EXISTS",
		"compute_node_members m",
		"m.user_id = $3",
	} {
		if !strings.Contains(listComputeSlicerNodesSQL, want) {
			t.Fatalf("list SQL missing %q", want)
		}
	}
}
