package issue

import (
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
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
