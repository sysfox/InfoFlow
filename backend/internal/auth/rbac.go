package auth

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/jackc/pgx/v5"
	"github.com/infoflow/infoflow/backend/internal/db"
)

const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleGuest  = "guest"

	ProjectRoleAdmin  = "admin"
	ProjectRoleMember = "member"
	ProjectRoleViewer = "viewer"
)

type ProjectAccess struct {
	WorkspaceRole    string
	ProjectRole      string
	IsPrivate        bool
	CanRead          bool
	CanWrite         bool
	CanAdmin         bool
	CanDeleteProject bool
}

func GetWorkspaceRole(ctx context.Context, db *db.Manager, wsID, userID uuid.UUID) (string, error) {
	var role string
	err := db.QueryRow(ctx, `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
	`, wsID, userID).Scan(&role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("workspace not found")
		}
		return "", err
	}
	return role, nil
}

func RequireWorkspaceRole(ctx context.Context, db *db.Manager, wsID, userID uuid.UUID, allowed ...string) (string, error) {
	role, err := GetWorkspaceRole(ctx, db, wsID, userID)
	if err != nil {
		return "", err
	}
	for _, a := range allowed {
		if role == a {
			return role, nil
		}
	}
	return "", httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions")
}

func IsWorkspaceManager(role string) bool {
	return role == RoleOwner || role == RoleAdmin
}

// GetProjectAccess enforces the InfoFlow workspace + project RBAC matrix:
// - workspace owner/admin: implicit admin + delete on all projects (including private)
// - workspace member: implicit member on public projects (overridden by project_members); explicit only on private
// - workspace guest: strictly read-only on explicitly assigned project_members rows
func GetProjectAccess(ctx context.Context, db *db.Manager, wsID, projID, userID uuid.UUID) (ProjectAccess, error) {
	wsRole, err := GetWorkspaceRole(ctx, db, wsID, userID)
	if err != nil {
		return ProjectAccess{}, err
	}

	var isPrivate bool
	var projRole *string
	err = db.QueryRow(ctx, `
		SELECT p.is_private, pm.role
		FROM projects p
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $3
		WHERE p.id = $1 AND p.workspace_id = $2
	`, projID, wsID, userID).Scan(&isPrivate, &projRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProjectAccess{}, httpx.NotFound("project not found")
		}
		return ProjectAccess{}, err
	}

	access := ProjectAccess{
		WorkspaceRole: wsRole,
		IsPrivate:     isPrivate,
	}

	switch wsRole {
	case RoleOwner, RoleAdmin:
		access.ProjectRole = ProjectRoleAdmin
		access.CanRead = true
		access.CanWrite = true
		access.CanAdmin = true
		access.CanDeleteProject = true
	case RoleMember:
		if isPrivate && projRole == nil {
			return ProjectAccess{}, httpx.NotFound("project not found")
		}
		effective := ProjectRoleMember
		if projRole != nil {
			effective = *projRole
		}
		access.ProjectRole = effective
		access.CanRead = true
		access.CanWrite = effective == ProjectRoleMember || effective == ProjectRoleAdmin
		access.CanAdmin = effective == ProjectRoleAdmin
	case RoleGuest:
		if projRole == nil {
			return ProjectAccess{}, httpx.NotFound("project not found")
		}
		access.ProjectRole = ProjectRoleViewer
		access.CanRead = true
		access.CanWrite = false
		access.CanAdmin = false
	default:
		return ProjectAccess{}, httpx.Forbidden("FORBIDDEN", "unknown workspace role")
	}

	return access, nil
}

// AccessibleProjectIDs returns the set of project IDs visible to userID in wsID.
// If allProjects is true (owner/admin), callers may skip filtering by project ID.
func AccessibleProjectIDs(ctx context.Context, db *db.Manager, wsID, userID uuid.UUID) (ids map[uuid.UUID]struct{}, allProjects bool, wsRole string, err error) {
	wsRole, err = GetWorkspaceRole(ctx, db, wsID, userID)
	if err != nil {
		return nil, false, "", err
	}
	if IsWorkspaceManager(wsRole) {
		return nil, true, wsRole, nil
	}
	ids = make(map[uuid.UUID]struct{})
	var rows pgx.Rows
	if wsRole == RoleGuest {
		rows, err = db.Query(ctx, `
			SELECT p.id FROM projects p
			JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
			WHERE p.workspace_id = $1
		`, wsID, userID)
	} else {
		rows, err = db.Query(ctx, `
			SELECT p.id FROM projects p
			LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
			WHERE p.workspace_id = $1 AND (p.is_private = FALSE OR pm.user_id IS NOT NULL)
		`, wsID, userID)
	}
	if err != nil {
		return nil, false, wsRole, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid uuid.UUID
		if scanErr := rows.Scan(&pid); scanErr != nil {
			return nil, false, wsRole, scanErr
		}
		ids[pid] = struct{}{}
	}
	return ids, false, wsRole, rows.Err()
}

// IsInstanceOwner reports whether userID holds the owner role in at least one workspace.
func IsInstanceOwner(ctx context.Context, db *db.Manager, userID uuid.UUID) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM workspace_members
			WHERE user_id = $1 AND role = 'owner'
		)
	`, userID).Scan(&ok)
	return ok, err
}

// RequireSystemOwner restricts operational admin routes to authenticated workspace owners.
func RequireSystemOwner(db *db.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok {
				httpx.WriteError(w, httpx.Unauthorized("authentication required"))
				return
			}
			isOwner, err := IsInstanceOwner(r.Context(), db, p.UserID)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if !isOwner {
				httpx.WriteError(w, httpx.Forbidden("ADMIN_REQUIRED", "system owner privileges are required"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
