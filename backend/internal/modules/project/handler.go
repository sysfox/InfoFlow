package project

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	metaCacheTTL       = 5 * time.Minute
	maxIdentifierRunes = 64
	maxIdentifierBytes = 256
)

var hexColorRe = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// validateIdentifier trims surrounding whitespace and enforces only minimal safety guards:
// non-empty, bounded length, no control characters, and no path separators ('/' or '\').
// Preserves exact casing, Unicode/CJK, digits-first, symbols, and internal spaces.
func validateIdentifier(raw string) (string, error) {
	identifier := strings.TrimSpace(raw)
	if identifier == "" {
		return "", httpx.BadRequest("INVALID_IDENTIFIER", "identifier is required")
	}
	if utf8.RuneCountInString(identifier) > maxIdentifierRunes || len(identifier) > maxIdentifierBytes {
		return "", httpx.BadRequest("INVALID_IDENTIFIER", "identifier must be at most 64 characters")
	}
	for _, r := range identifier {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return "", httpx.BadRequest("INVALID_IDENTIFIER", "identifier must not contain control characters or path separators")
		}
	}
	return identifier, nil
}

type Handler struct {
	db            *db.Manager
	redis         *redisx.Client
	broker        *realtime.Broker
	store         storage.ObjectStore
	svc           storage.Service
	signingSecret string
}

func NewHandler(db *db.Manager, redis *redisx.Client, broker *realtime.Broker) *Handler {
	return &Handler{
		db:     db,
		redis:  redis,
		broker: broker,
	}
}

func (h *Handler) WithStorage(store storage.ObjectStore) *Handler {
	h.store = store
	return h
}

func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	if svc != nil {
		svc.RegisterUsageProvider(projectLogoUsageProvider{db: h.db})
	}
	return h
}

func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

type Project struct {
	ID             uuid.UUID `json:"id"`
	WorkspaceID    uuid.UUID `json:"workspace_id"`
	Name           string    `json:"name"`
	Identifier     string    `json:"identifier"`
	Description    string    `json:"description"`
	Icon           string    `json:"icon"`
	LogoURL        string    `json:"logo_url"`
	IsPrivate      bool      `json:"is_private"`
	IsArchived     bool      `json:"is_archived"`
	IssueCounter   int       `json:"issue_counter"`
	CreatedBy      uuid.UUID `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	ProjectRole    string    `json:"project_role,omitempty"`
	IssueCount     int64     `json:"issue_count"`
	OpenIssueCount int64     `json:"open_issue_count"`
}

type State struct {
	ID         uuid.UUID `json:"id"`
	ProjectID  uuid.UUID `json:"project_id"`
	Name       string    `json:"name"`
	Color      string    `json:"color"`
	StateGroup string    `json:"state_group"`
	Position   string    `json:"position"`
	IsDefault  bool      `json:"is_default"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Label struct {
	ID        uuid.UUID `json:"id"`
	ProjectID uuid.UUID `json:"project_id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"created_at"`
}

type ProjectMember struct {
	ProjectID   uuid.UUID `json:"project_id"`
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
	Role        string    `json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

type AccessSummary struct {
	WorkspaceRole    string `json:"workspace_role"`
	ProjectRole      string `json:"project_role"`
	IsPrivate        bool   `json:"is_private"`
	CanRead          bool   `json:"can_read"`
	CanWrite         bool   `json:"can_write"`
	CanAdmin         bool   `json:"can_admin"`
	CanDeleteProject bool   `json:"can_delete_project"`
}

type ProjectDetail struct {
	Project
	States []State       `json:"states"`
	Labels []Label       `json:"labels"`
	Access AccessSummary `json:"access"`
}

type cachedProjectMeta struct {
	Project     Project `json:"project"`
	LogoBackend string  `json:"logo_backend,omitempty"`
	LogoBucket  string  `json:"logo_bucket,omitempty"`
	LogoKey     string  `json:"logo_key,omitempty"`
	LogoCT      string  `json:"logo_content_type,omitempty"`
	States      []State `json:"states"`
	Labels      []Label `json:"labels"`
}

func metaCacheKey(projID uuid.UUID) string {
	return "if:cache:proj:" + projID.String() + ":meta"
}

func (h *Handler) invalidateMetaCache(ctx context.Context, projID uuid.UUID) {
	if h.redis != nil {
		h.redis.Del(ctx, metaCacheKey(projID))
	}
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var query string
	switch wsRole {
	case auth.RoleOwner, auth.RoleAdmin:
		query = `
			SELECT p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
			       p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
			       p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
			       'admin' AS project_role,
			       COALESCE(ic.total_count, 0),
			       COALESCE(ic.open_count, 0)
			FROM projects p
			LEFT JOIN (
				SELECT i.project_id,
				       COUNT(*) AS total_count,
				       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled')) AS open_count
				FROM issues i
				JOIN states s ON s.id = i.state_id
				GROUP BY i.project_id
			) ic ON ic.project_id = p.id
			WHERE p.workspace_id = $1
			ORDER BY p.is_archived ASC, p.created_at ASC
		`
	case auth.RoleGuest:
		query = `
			SELECT p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
			       p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
			       p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
			       'viewer' AS project_role,
			       COALESCE(ic.total_count, 0),
			       COALESCE(ic.open_count, 0)
			FROM projects p
			JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
			LEFT JOIN (
				SELECT i.project_id,
				       COUNT(*) AS total_count,
				       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled')) AS open_count
				FROM issues i
				JOIN states s ON s.id = i.state_id
				GROUP BY i.project_id
			) ic ON ic.project_id = p.id
			WHERE p.workspace_id = $1
			ORDER BY p.is_archived ASC, p.created_at ASC
		`
	default: // member
		query = `
			SELECT p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
			       p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
			       p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
			       COALESCE(pm.role, 'member') AS project_role,
			       COALESCE(ic.total_count, 0),
			       COALESCE(ic.open_count, 0)
			FROM projects p
			LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
			LEFT JOIN (
				SELECT i.project_id,
				       COUNT(*) AS total_count,
				       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled')) AS open_count
				FROM issues i
				JOIN states s ON s.id = i.state_id
				GROUP BY i.project_id
			) ic ON ic.project_id = p.id
			WHERE p.workspace_id = $1 AND (p.is_private = FALSE OR pm.user_id IS NOT NULL)
			ORDER BY p.is_archived ASC, p.created_at ASC
		`
	}

	var rows pgx.Rows
	if auth.IsWorkspaceManager(wsRole) {
		rows, err = h.db.Query(r.Context(), query, wsID)
	} else {
		rows, err = h.db.Query(r.Context(), query, wsID, principal.UserID)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := []Project{}
	for rows.Next() {
		var p Project
		var lgBackend, lgBucket, lgKey, lgCT string
		if err := rows.Scan(
			&p.ID, &p.WorkspaceID, &p.Name, &p.Identifier, &p.Description, &p.Icon,
			&lgBackend, &lgBucket, &lgKey, &lgCT,
			&p.IsPrivate, &p.IsArchived, &p.IssueCounter, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
			&p.ProjectRole, &p.IssueCount, &p.OpenIssueCount,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		p.LogoURL = storage.ResolveProjectLogoURL(r.Context(), h.svc, h.signingSecret, wsID, p.ID, lgBackend, lgBucket, lgKey, lgCT)
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req struct {
		Name        string  `json:"name"`
		Identifier  string  `json:"identifier"`
		Description *string `json:"description"`
		Icon        *string `json:"icon"`
		IsPrivate   *bool   `json:"is_private"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "project name must be between 1 and 120 characters"))
		return
	}

	identifier, err := validateIdentifier(req.Identifier)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	description := ""
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
		if len(description) > 2000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 2000 characters"))
			return
		}
	}

	icon := "folder"
	if req.Icon != nil && strings.TrimSpace(*req.Icon) != "" {
		icon = strings.TrimSpace(*req.Icon)
		if len(icon) > 40 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ICON", "icon must be at most 40 characters"))
			return
		}
	}

	isPrivate := false
	if req.IsPrivate != nil {
		isPrivate = *req.IsPrivate
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	projID := id.New()
	var proj Project
	err = tx.QueryRow(r.Context(), `
		INSERT INTO projects (id, workspace_id, name, identifier, description, icon, is_private, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, workspace_id, name, identifier, description, icon, is_private, is_archived, issue_counter, created_by, created_at, updated_at
	`, projID, wsID, name, identifier, description, icon, isPrivate, principal.UserID).Scan(
		&proj.ID, &proj.WorkspaceID, &proj.Name, &proj.Identifier, &proj.Description, &proj.Icon,
		&proj.IsPrivate, &proj.IsArchived, &proj.IssueCounter, &proj.CreatedBy, &proj.CreatedAt, &proj.UpdatedAt,
	)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("IDENTIFIER_TAKEN", "a project with this identifier already exists in the workspace"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(r.Context(), `
		INSERT INTO project_members (project_id, user_id, role)
		VALUES ($1, $2, $3)
	`, projID, principal.UserID, auth.ProjectRoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	defaultStates := []struct {
		name      string
		group     string
		color     string
		position  string
		isDefault bool
	}{
		{"Backlog", "backlog", "#94a3b8", "a0", false},
		{"Todo", "unstarted", "#64748b", "a1", true},
		{"In Progress", "started", "#f59e0b", "a2", false},
		{"Done", "completed", "#10b981", "a3", false},
		{"Cancelled", "cancelled", "#ef4444", "a4", false},
	}
	for _, s := range defaultStates {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO states (id, project_id, name, color, state_group, position, is_default)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, id.New(), projID, s.name, s.color, s.group, s.position, s.isDefault); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	proj.ProjectRole = auth.ProjectRoleAdmin

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.created",
		WorkspaceID: wsID,
		ProjectID:   &proj.ID,
		EntityID:    &proj.ID,
	})

	if actor, ok := auth.PrincipalFromContext(r.Context()); ok {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelInfo,
			Category:    sysaudit.CategoryProject,
			Action:      "project.created",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "created project",
			ActorUserID: &actor.UserID,
			ActorEmail:  actor.Email,
			ActorName:   actor.Name,
			WorkspaceID: &wsID,
			TargetType:  "project",
			TargetID:    proj.ID.String(),
			TargetLabel: proj.Name,
			Details:     map[string]any{"identifier": proj.Identifier, "is_private": proj.IsPrivate},
		})
	}
	httpx.WriteJSON(w, http.StatusCreated, proj)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var meta cachedProjectMeta
	cacheKey := metaCacheKey(projID)
	if h.redis == nil || !h.redis.GetJSON(r.Context(), cacheKey, &meta) {
		err = h.db.QueryRow(r.Context(), `
			SELECT p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
			       p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
			       p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
			       (SELECT COUNT(*) FROM issues i WHERE i.project_id = p.id) AS issue_count,
			       (SELECT COUNT(*) FROM issues i JOIN states s ON s.id = i.state_id
			        WHERE i.project_id = p.id AND s.state_group NOT IN ('completed', 'cancelled')) AS open_issue_count
			FROM projects p
			WHERE p.id = $1 AND p.workspace_id = $2
		`, projID, wsID).Scan(
			&meta.Project.ID, &meta.Project.WorkspaceID, &meta.Project.Name, &meta.Project.Identifier,
			&meta.Project.Description, &meta.Project.Icon,
			&meta.LogoBackend, &meta.LogoBucket, &meta.LogoKey, &meta.LogoCT,
			&meta.Project.IsPrivate, &meta.Project.IsArchived,
			&meta.Project.IssueCounter, &meta.Project.CreatedBy, &meta.Project.CreatedAt, &meta.Project.UpdatedAt,
			&meta.Project.IssueCount, &meta.Project.OpenIssueCount,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.NotFound("project not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}

		states, err := h.fetchStates(r.Context(), projID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		labels, err := h.fetchLabels(r.Context(), projID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		meta.States = states
		meta.Labels = labels

		if h.redis != nil {
			h.redis.SetJSON(r.Context(), cacheKey, meta, metaCacheTTL)
		}
	}

	if meta.States == nil {
		meta.States = []State{}
	}
	if meta.Labels == nil {
		meta.Labels = []Label{}
	}
	meta.Project.ProjectRole = access.ProjectRole
	meta.Project.LogoURL = storage.ResolveProjectLogoURL(r.Context(), h.svc, h.signingSecret, wsID, meta.Project.ID, meta.LogoBackend, meta.LogoBucket, meta.LogoKey, meta.LogoCT)

	detail := ProjectDetail{
		Project: meta.Project,
		States:  meta.States,
		Labels:  meta.Labels,
		Access: AccessSummary{
			WorkspaceRole:    access.WorkspaceRole,
			ProjectRole:      access.ProjectRole,
			IsPrivate:        access.IsPrivate,
			CanRead:          access.CanRead,
			CanWrite:         access.CanWrite,
			CanAdmin:         access.CanAdmin,
			CanDeleteProject: access.CanDeleteProject,
		},
	}

	httpx.WriteJSON(w, http.StatusOK, detail)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Name        *string `json:"name"`
		Identifier  *string `json:"identifier"`
		Description *string `json:"description"`
		Icon        *string `json:"icon"`
		IsPrivate   *bool   `json:"is_private"`
		IsArchived  *bool   `json:"is_archived"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 120 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "project name must be between 1 and 120 characters"))
			return
		}
		name = &trimmed
	}

	var identifier *string
	if req.Identifier != nil {
		validated, idErr := validateIdentifier(*req.Identifier)
		if idErr != nil {
			httpx.WriteError(w, idErr)
			return
		}
		identifier = &validated
	}

	var description *string
	if req.Description != nil {
		trimmed := strings.TrimSpace(*req.Description)
		if len(trimmed) > 2000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 2000 characters"))
			return
		}
		description = &trimmed
	}

	var icon *string
	if req.Icon != nil {
		trimmed := strings.TrimSpace(*req.Icon)
		if trimmed == "" || len(trimmed) > 40 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ICON", "icon must be between 1 and 40 characters"))
			return
		}
		icon = &trimmed
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var prevIdentifier string
	if err := tx.QueryRow(r.Context(), `
		SELECT identifier FROM projects
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, projID, wsID).Scan(&prevIdentifier); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var proj Project
	var lgBackend, lgBucket, lgKey, lgCT string
	err = tx.QueryRow(r.Context(), `
		UPDATE projects p
		SET name        = COALESCE($3, name),
		    identifier  = COALESCE($4, identifier),
		    description = COALESCE($5, description),
		    icon        = COALESCE($6, icon),
		    is_private  = COALESCE($7, is_private),
		    is_archived = COALESCE($8, is_archived),
		    updated_at  = NOW()
		WHERE p.id = $1 AND p.workspace_id = $2
		RETURNING p.id, p.workspace_id, p.name, p.identifier, p.description, p.icon,
		          p.logo_storage_backend, p.logo_storage_bucket, p.logo_storage_key, p.logo_content_type,
		          p.is_private, p.is_archived, p.issue_counter, p.created_by, p.created_at, p.updated_at,
		          (SELECT COUNT(*) FROM issues i WHERE i.project_id = p.id),
		          (SELECT COUNT(*) FROM issues i JOIN states s ON s.id = i.state_id
		           WHERE i.project_id = p.id AND s.state_group NOT IN ('completed', 'cancelled'))
	`, projID, wsID, name, identifier, description, icon, req.IsPrivate, req.IsArchived).Scan(
		&proj.ID, &proj.WorkspaceID, &proj.Name, &proj.Identifier, &proj.Description, &proj.Icon,
		&lgBackend, &lgBucket, &lgKey, &lgCT,
		&proj.IsPrivate, &proj.IsArchived, &proj.IssueCounter, &proj.CreatedBy, &proj.CreatedAt, &proj.UpdatedAt,
		&proj.IssueCount, &proj.OpenIssueCount,
	)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("IDENTIFIER_TAKEN", "a project with this identifier already exists in the workspace"))
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if identifier != nil && *identifier != prevIdentifier {
		if _, err := tx.Exec(r.Context(), `
			UPDATE issues
			SET identifier = $1 || '-' || sequence_id::text,
			    updated_at = NOW()
			WHERE project_id = $2 AND workspace_id = $3
		`, *identifier, projID, wsID); err != nil {
			if isUniqueViolation(err) {
				httpx.WriteError(w, httpx.Conflict("ISSUE_IDENTIFIER_CONFLICT", "one or more renamed issue identifiers collide with existing issues in the workspace"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	proj.ProjectRole = access.ProjectRole
	proj.LogoURL = storage.ResolveProjectLogoURL(r.Context(), h.svc, h.signingSecret, wsID, proj.ID, lgBackend, lgBucket, lgKey, lgCT)
	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &projID,
	})

	if actor, ok := auth.PrincipalFromContext(r.Context()); ok {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelInfo,
			Category:    sysaudit.CategoryProject,
			Action:      "project.updated",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "updated project settings",
			ActorUserID: &actor.UserID,
			ActorEmail:  actor.Email,
			ActorName:   actor.Name,
			WorkspaceID: &wsID,
			TargetType:  "project",
			TargetID:    projID.String(),
			TargetLabel: proj.Name,
			Details:     map[string]any{"identifier": proj.Identifier, "is_archived": proj.IsArchived},
		})
	}
	httpx.WriteJSON(w, http.StatusOK, proj)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanDeleteProject {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace owners and admins can delete projects"))
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// Collect attachment storage refs before cascade deletion so files can be removed post-commit.
	attRows, err := tx.Query(r.Context(), `
		SELECT storage_backend, storage_bucket, storage_key FROM attachments
		WHERE workspace_id = $1 AND project_id = $2
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var storageRefs []storage.ObjectRef
	for attRows.Next() {
		var ref storage.ObjectRef
		if scanErr := attRows.Scan(&ref.Backend, &ref.Bucket, &ref.Key); scanErr != nil {
			attRows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		storageRefs = append(storageRefs, ref)
	}
	if err := attRows.Err(); err != nil {
		attRows.Close()
		httpx.WriteError(w, err)
		return
	}
	attRows.Close()

	// Collect project logo storage ref before deletion.
	var logoRef storage.ObjectRef
	if logoErr := tx.QueryRow(r.Context(), `
		SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key
		FROM projects WHERE id = $1 AND workspace_id = $2
	`, projID, wsID).Scan(&logoRef.Backend, &logoRef.Bucket, &logoRef.Key); logoErr == nil && strings.TrimSpace(logoRef.Key) != "" {
		storageRefs = append(storageRefs, logoRef)
	}

	// Delete issues before project so issues.state_id ON DELETE RESTRICT cannot trip during cascade.
	if _, err := tx.Exec(r.Context(), "DELETE FROM issues WHERE project_id = $1 AND workspace_id = $2", projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := tx.Exec(r.Context(), "DELETE FROM projects WHERE id = $1 AND workspace_id = $2", projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("project not found"))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if h.store != nil || h.svc != nil {
		for _, ref := range storageRefs {
			if ref.Backend == "" {
				ref.Backend = storage.BackendLocal
			}
			var delErr error
			if h.svc != nil && (ref.Backend == storage.BackendS3 || h.store == nil) {
				delErr = h.svc.DeleteObject(r.Context(), ref)
			} else if h.store != nil && ref.Backend == storage.BackendLocal {
				delErr = h.store.Delete(r.Context(), ref.Key)
			}
			if delErr != nil {
				slog.Warn("failed to remove project attachment object", "project_id", projID, "storage_backend", ref.Backend, "storage_key", ref.Key, "err", delErr)
			}
		}
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &projID,
	})

	if actor, ok := auth.PrincipalFromContext(r.Context()); ok {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelWarn,
			Category:    sysaudit.CategoryProject,
			Action:      "project.deleted",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "deleted project",
			ActorUserID: &actor.UserID,
			ActorEmail:  actor.Email,
			ActorName:   actor.Name,
			WorkspaceID: &wsID,
			TargetType:  "project",
			TargetID:    projID.String(),
		})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanRead {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient project permissions"))
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT pm.project_id, u.id, u.email, u.name, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       pm.role, pm.joined_at
		FROM project_members pm
		JOIN users u ON u.id = pm.user_id
		WHERE pm.project_id = $1
		ORDER BY
			CASE pm.role
				WHEN 'admin' THEN 1
				WHEN 'member' THEN 2
				WHEN 'viewer' THEN 3
				ELSE 4
			END ASC,
			pm.joined_at ASC
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	members := []ProjectMember{}
	for rows.Next() {
		var m ProjectMember
		var avBackend, avBucket, avKey, avCT string
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Email, &m.Name, &m.AvatarColor, &avBackend, &avBucket, &avKey, &avCT, &m.Role, &m.JoinedAt); err != nil {
			httpx.WriteError(w, err)
			return
		}
		m.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, m.UserID, avBackend, avBucket, avKey, avCT)
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	maskMemberEmailsForGuest(members, access.WorkspaceRole, principal.UserID)
	httpx.WriteJSON(w, http.StatusOK, members)
}

// maskMemberEmailsForGuest hides other members' emails from workspace guests,
// matching the workspace members endpoint (guests only ever see themselves there).
func maskMemberEmailsForGuest(members []ProjectMember, wsRole string, viewerID uuid.UUID) {
	if wsRole != auth.RoleGuest {
		return
	}
	for i := range members {
		if members[i].UserID != viewerID {
			members[i].Email = ""
		}
	}
}

func (h *Handler) AddMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		UserID uuid.UUID `json:"user_id"`
		Role   string    `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.UserID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_USER_ID", "user_id is required"))
		return
	}
	role := strings.TrimSpace(req.Role)
	if !isValidProjectRole(role) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "role must be one of admin, member, viewer"))
		return
	}

	var targetWSRole string
	err = h.db.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
	`, wsID, req.UserID).Scan(&targetWSRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.BadRequest("NOT_WORKSPACE_MEMBER", "user must be a workspace member before joining a project"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if targetWSRole == auth.RoleGuest && role != auth.ProjectRoleViewer {
		httpx.WriteError(w, httpx.BadRequest("GUEST_READONLY", "workspace guests may only be assigned the viewer project role"))
		return
	}

	var m ProjectMember
	var avBackend, avBucket, avKey, avCT string
	err = h.db.QueryRow(r.Context(), `
		WITH upserted AS (
			INSERT INTO project_members (project_id, user_id, role)
			VALUES ($1, $2, $3)
			ON CONFLICT (project_id, user_id) DO UPDATE
			SET role = EXCLUDED.role
			RETURNING project_id, user_id, role, joined_at
		)
		SELECT up.project_id, u.id, u.email, u.name, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       up.role, up.joined_at
		FROM upserted up
		JOIN users u ON u.id = up.user_id
	`, projID, req.UserID, role).Scan(
		&m.ProjectID, &m.UserID, &m.Email, &m.Name, &m.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&m.Role, &m.JoinedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	m.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, m.UserID, avBackend, avBucket, avKey, avCT)

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &req.UserID,
	})

	httpx.WriteJSON(w, http.StatusCreated, m)
}

func (h *Handler) UpdateMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Role string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	role := strings.TrimSpace(req.Role)
	if !isValidProjectRole(role) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "role must be one of admin, member, viewer"))
		return
	}

	var targetWSRole string
	err = h.db.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
	`, wsID, targetUserID).Scan(&targetWSRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project member not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if targetWSRole == auth.RoleGuest && role != auth.ProjectRoleViewer {
		httpx.WriteError(w, httpx.BadRequest("GUEST_READONLY", "workspace guests may only be assigned the viewer project role"))
		return
	}

	var m ProjectMember
	var avBackend, avBucket, avKey, avCT string
	err = h.db.QueryRow(r.Context(), `
		UPDATE project_members pm
		SET role = $3
		FROM users u
		WHERE pm.project_id = $1 AND pm.user_id = $2 AND u.id = pm.user_id
		RETURNING pm.project_id, u.id, u.email, u.name, u.avatar_color,
		          u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		          pm.role, pm.joined_at
	`, projID, targetUserID, role).Scan(
		&m.ProjectID, &m.UserID, &m.Email, &m.Name, &m.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&m.Role, &m.JoinedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project member not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	m.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, m.UserID, avBackend, avBucket, avKey, avCT)

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &targetUserID,
	})

	httpx.WriteJSON(w, http.StatusOK, m)
}

func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM project_members
		WHERE project_id = $1 AND user_id = $2
	`, projID, targetUserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("project member not found"))
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.removed",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &targetUserID,
	})

	if actor, ok := auth.PrincipalFromContext(r.Context()); ok {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelWarn,
			Category:    sysaudit.CategoryUser,
			Action:      "project.member.removed",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "removed project member",
			ActorUserID: &actor.UserID,
			ActorEmail:  actor.Email,
			ActorName:   actor.Name,
			WorkspaceID: &wsID,
			TargetType:  "user",
			TargetID:    targetUserID.String(),
			Details:     map[string]any{"project_id": projID.String()},
		})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListStates(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanRead {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient project permissions"))
		return
	}

	states, err := h.fetchStates(r.Context(), projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, states)
}

func (h *Handler) CreateState(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Name       string  `json:"name"`
		Color      *string `json:"color"`
		StateGroup string  `json:"state_group"`
		Position   *string `json:"position"`
		IsDefault  *bool   `json:"is_default"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 60 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "state name must be between 1 and 60 characters"))
		return
	}

	group := strings.TrimSpace(req.StateGroup)
	if !isValidStateGroup(group) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATE_GROUP", "state_group must be one of backlog, unstarted, started, completed, cancelled"))
		return
	}

	color := "#64748b"
	if req.Color != nil && strings.TrimSpace(*req.Color) != "" {
		c := strings.TrimSpace(*req.Color)
		if !hexColorRe.MatchString(c) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a hex color like #64748b"))
			return
		}
		color = c
	}

	isDefault := req.IsDefault != nil && *req.IsDefault

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	position := ""
	if req.Position != nil && strings.TrimSpace(*req.Position) != "" {
		position = strings.TrimSpace(*req.Position)
	} else {
		var maxPos *string
		if err := tx.QueryRow(r.Context(), "SELECT MAX(position) FROM states WHERE project_id = $1", projID).Scan(&maxPos); err != nil {
			httpx.WriteError(w, err)
			return
		}
		position = nextPosition(maxPos)
	}

	if isDefault {
		if _, err := tx.Exec(r.Context(), "UPDATE states SET is_default = FALSE WHERE project_id = $1 AND is_default = TRUE", projID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var st State
	err = tx.QueryRow(r.Context(), `
		INSERT INTO states (id, project_id, name, color, state_group, position, is_default)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, project_id, name, color, state_group, position, is_default, created_at, updated_at
	`, id.New(), projID, name, color, group, position, isDefault).Scan(
		&st.ID, &st.ProjectID, &st.Name, &st.Color, &st.StateGroup, &st.Position, &st.IsDefault, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("STATE_EXISTS", "a state with this name already exists in the project"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &st.ID,
	})

	httpx.WriteJSON(w, http.StatusCreated, st)
}

func (h *Handler) UpdateState(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	stateID, err := httpx.ParseUUIDParam(r, "stateId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Name       *string `json:"name"`
		Color      *string `json:"color"`
		StateGroup *string `json:"state_group"`
		Position   *string `json:"position"`
		IsDefault  *bool   `json:"is_default"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 60 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "state name must be between 1 and 60 characters"))
			return
		}
		name = &trimmed
	}

	var color *string
	if req.Color != nil {
		c := strings.TrimSpace(*req.Color)
		if !hexColorRe.MatchString(c) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a hex color like #64748b"))
			return
		}
		color = &c
	}

	var group *string
	if req.StateGroup != nil {
		g := strings.TrimSpace(*req.StateGroup)
		if !isValidStateGroup(g) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATE_GROUP", "state_group must be one of backlog, unstarted, started, completed, cancelled"))
			return
		}
		group = &g
	}

	var position *string
	if req.Position != nil {
		p := strings.TrimSpace(*req.Position)
		if p == "" {
			httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position cannot be empty"))
			return
		}
		position = &p
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var exists bool
	if err := tx.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)", stateID, projID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("state not found"))
		return
	}

	if req.IsDefault != nil && *req.IsDefault {
		if _, err := tx.Exec(r.Context(), "UPDATE states SET is_default = FALSE WHERE project_id = $1 AND id <> $2 AND is_default = TRUE", projID, stateID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var st State
	err = tx.QueryRow(r.Context(), `
		UPDATE states
		SET name        = COALESCE($3, name),
		    color       = COALESCE($4, color),
		    state_group = COALESCE($5, state_group),
		    position    = COALESCE($6, position),
		    is_default  = COALESCE($7, is_default),
		    updated_at  = NOW()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, name, color, state_group, position, is_default, created_at, updated_at
	`, stateID, projID, name, color, group, position, req.IsDefault).Scan(
		&st.ID, &st.ProjectID, &st.Name, &st.Color, &st.StateGroup, &st.Position, &st.IsDefault, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("STATE_EXISTS", "a state with this name already exists in the project"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &st.ID,
	})

	httpx.WriteJSON(w, http.StatusOK, st)
}

func (h *Handler) DeleteState(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	stateID, err := httpx.ParseUUIDParam(r, "stateId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var targetStateID uuid.UUID
	hasTarget := false
	if rawTarget := strings.TrimSpace(r.URL.Query().Get("target_state_id")); rawTarget != "" {
		targetStateID, err = id.Parse(rawTarget)
		if err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_STATE", "invalid target_state_id identifier"))
			return
		}
		if targetStateID == stateID {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_STATE", "target_state_id must be different from the deleted state"))
			return
		}
		hasTarget = true
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	rows, err := tx.Query(r.Context(), `
		SELECT id, is_default
		FROM states
		WHERE project_id = $1
		ORDER BY position ASC, created_at ASC
		FOR UPDATE
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	type stateRef struct {
		id        uuid.UUID
		isDefault bool
	}
	var allStates []stateRef
	found := false
	wasDefault := false
	targetValid := false
	for rows.Next() {
		var sr stateRef
		if scanErr := rows.Scan(&sr.id, &sr.isDefault); scanErr != nil {
			rows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		allStates = append(allStates, sr)
		if sr.id == stateID {
			found = true
			wasDefault = sr.isDefault
		}
		if hasTarget && sr.id == targetStateID {
			targetValid = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if !found {
		httpx.WriteError(w, httpx.NotFound("state not found"))
		return
	}
	if len(allStates) <= 1 {
		httpx.WriteError(w, httpx.Conflict("LAST_STATE", "cannot delete the last state in a project"))
		return
	}
	if hasTarget && !targetValid {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_STATE", "target_state_id does not belong to this project"))
		return
	}

	var issueCount int64
	if err := tx.QueryRow(r.Context(), "SELECT COUNT(*) FROM issues WHERE project_id = $1 AND state_id = $2", projID, stateID).Scan(&issueCount); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if issueCount > 0 {
		if !hasTarget {
			httpx.WriteError(w, httpx.Conflict("STATE_IN_USE", "state is referenced by existing issues; provide target_state_id to migrate them"))
			return
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE issues
			SET state_id = $1, updated_at = NOW()
			WHERE project_id = $2 AND state_id = $3
		`, targetStateID, projID, stateID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if _, err := tx.Exec(r.Context(), "DELETE FROM states WHERE id = $1 AND project_id = $2", stateID, projID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if wasDefault {
		promoteID := targetStateID
		if !hasTarget {
			for _, sr := range allStates {
				if sr.id != stateID {
					promoteID = sr.id
					break
				}
			}
		}
		if _, err := tx.Exec(r.Context(), "UPDATE states SET is_default = TRUE, updated_at = NOW() WHERE id = $1 AND project_id = $2", promoteID, projID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &stateID,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListLabels(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanRead {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient project permissions"))
		return
	}

	labels, err := h.fetchLabels(r.Context(), projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, labels)
}

func (h *Handler) CreateLabel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Name  string  `json:"name"`
		Color *string `json:"color"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 60 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "label name must be between 1 and 60 characters"))
		return
	}

	color := "#3f76ff"
	if req.Color != nil && strings.TrimSpace(*req.Color) != "" {
		c := strings.TrimSpace(*req.Color)
		if !hexColorRe.MatchString(c) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a hex color like #3f76ff"))
			return
		}
		color = c
	}

	var lbl Label
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO labels (id, project_id, name, color)
		VALUES ($1, $2, $3, $4)
		RETURNING id, project_id, name, color, created_at
	`, id.New(), projID, name, color).Scan(&lbl.ID, &lbl.ProjectID, &lbl.Name, &lbl.Color, &lbl.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("LABEL_EXISTS", "a label with this name already exists in the project"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &lbl.ID,
	})

	httpx.WriteJSON(w, http.StatusCreated, lbl)
}

func (h *Handler) UpdateLabel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	labelID, err := httpx.ParseUUIDParam(r, "labelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	var req struct {
		Name  *string `json:"name"`
		Color *string `json:"color"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 60 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "label name must be between 1 and 60 characters"))
			return
		}
		name = &trimmed
	}

	var color *string
	if req.Color != nil {
		c := strings.TrimSpace(*req.Color)
		if !hexColorRe.MatchString(c) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a hex color like #3f76ff"))
			return
		}
		color = &c
	}

	var lbl Label
	err = h.db.QueryRow(r.Context(), `
		UPDATE labels
		SET name  = COALESCE($3, name),
		    color = COALESCE($4, color)
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, name, color, created_at
	`, labelID, projID, name, color).Scan(&lbl.ID, &lbl.ProjectID, &lbl.Name, &lbl.Color, &lbl.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("LABEL_EXISTS", "a label with this name already exists in the project"))
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("label not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &lbl.ID,
	})

	httpx.WriteJSON(w, http.StatusOK, lbl)
}

func (h *Handler) DeleteLabel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	labelID, err := httpx.ParseUUIDParam(r, "labelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required"))
		return
	}

	tag, err := h.db.Exec(r.Context(), "DELETE FROM labels WHERE id = $1 AND project_id = $2", labelID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("label not found"))
		return
	}

	h.invalidateMetaCache(r.Context(), projID)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "project.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &labelID,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) fetchStates(ctx context.Context, projID uuid.UUID) ([]State, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, project_id, name, color, state_group, position, is_default, created_at, updated_at
		FROM states
		WHERE project_id = $1
		ORDER BY position ASC, created_at ASC
	`, projID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	states := []State{}
	for rows.Next() {
		var s State
		if err := rows.Scan(&s.ID, &s.ProjectID, &s.Name, &s.Color, &s.StateGroup, &s.Position, &s.IsDefault, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		states = append(states, s)
	}
	return states, rows.Err()
}

func (h *Handler) fetchLabels(ctx context.Context, projID uuid.UUID) ([]Label, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, project_id, name, color, created_at
		FROM labels
		WHERE project_id = $1
		ORDER BY name ASC
	`, projID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	labels := []Label{}
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.ProjectID, &l.Name, &l.Color, &l.CreatedAt); err != nil {
			return nil, err
		}
		labels = append(labels, l)
	}
	return labels, rows.Err()
}

func isValidProjectRole(role string) bool {
	switch role {
	case auth.ProjectRoleAdmin, auth.ProjectRoleMember, auth.ProjectRoleViewer:
		return true
	default:
		return false
	}
}

func isValidStateGroup(group string) bool {
	switch group {
	case "backlog", "unstarted", "started", "completed", "cancelled":
		return true
	default:
		return false
	}
}

func nextPosition(maxPos *string) string {
	if maxPos == nil || *maxPos == "" {
		return "a0"
	}
	s := *maxPos
	last := s[len(s)-1]
	if last >= '0' && last < '9' {
		return s[:len(s)-1] + string(last+1)
	}
	if last == '9' {
		return s[:len(s)-1] + "a"
	}
	if last >= 'a' && last < 'z' {
		return s[:len(s)-1] + string(last+1)
	}
	return s + "0"
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
