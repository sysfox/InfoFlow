package planning

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/jackc/pgx/v5"
)

type InitiativeProjectSummary struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Identifier string    `json:"identifier"`
	Icon       string    `json:"icon"`
	IsPrivate  bool      `json:"is_private"`
	AddedAt    time.Time `json:"added_at"`
}

type Initiative struct {
	ID          uuid.UUID                  `json:"id"`
	WorkspaceID uuid.UUID                  `json:"workspace_id"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Color       string                     `json:"color"`
	Status      string                     `json:"status"`
	LeadID      *uuid.UUID                 `json:"lead_id"`
	StartDate   *string                    `json:"start_date"`
	TargetDate  *string                    `json:"target_date"`
	Position    string                     `json:"position"`
	CreatedBy   *uuid.UUID                 `json:"created_by"`
	Projects    []InitiativeProjectSummary `json:"projects"`
	CreatedAt   time.Time                  `json:"created_at"`
	UpdatedAt   time.Time                  `json:"updated_at"`
}

func validInitiativeStatus(s string) bool {
	switch s {
	case "planned", "in_progress", "at_risk", "completed", "cancelled":
		return true
	default:
		return false
	}
}

type createInitiativeRequest struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Color       string     `json:"color"`
	Status      string     `json:"status"`
	LeadID      *uuid.UUID `json:"lead_id"`
	StartDate   *string    `json:"start_date"`
	TargetDate  *string    `json:"target_date"`
	ProjectIDs  []string   `json:"project_ids"`
}

type updateInitiativeRequest struct {
	Name        *string        `json:"name"`
	Description *string        `json:"description"`
	Color       *string        `json:"color"`
	Status      *string        `json:"status"`
	LeadID      optionalUUID   `json:"lead_id"`
	StartDate   optionalString `json:"start_date"`
	TargetDate  optionalString `json:"target_date"`
	Position    *string        `json:"position"`
}

type attachProjectRequest struct {
	ProjectID string `json:"project_id"`
}

func hasProjectReadAccess(wsRole string, isPrivate bool, projRole *string) bool {
	switch wsRole {
	case auth.RoleOwner, auth.RoleAdmin:
		return true
	case auth.RoleMember:
		return !isPrivate || projRole != nil
	case auth.RoleGuest:
		return projRole != nil
	default:
		return false
	}
}

func (h *Handler) userInWorkspace(ctx context.Context, wsID, userID uuid.UUID) (bool, error) {
	var exists bool
	err := h.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
		)
	`, wsID, userID).Scan(&exists)
	return exists, err
}

func (h *Handler) userCanAccessProject(ctx context.Context, wsID, projID, userID uuid.UUID) (bool, error) {
	var (
		wsRole    string
		isPrivate bool
		projRole  *string
	)
	err := h.db.QueryRow(ctx, `
		SELECT wm.role, p.is_private, pm.role
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		JOIN projects p ON p.id = $3 AND p.workspace_id = $1
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
		WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
	`, wsID, userID, projID).Scan(&wsRole, &isPrivate, &projRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return hasProjectReadAccess(wsRole, isPrivate, projRole), nil
}

func (h *Handler) loadInitiativeProjects(ctx context.Context, initIDs []uuid.UUID, accessible map[uuid.UUID]struct{}, allProjects bool) (map[uuid.UUID][]InitiativeProjectSummary, error) {
	result := make(map[uuid.UUID][]InitiativeProjectSummary, len(initIDs))
	if len(initIDs) == 0 {
		return result, nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT ip.initiative_id, p.id, p.name, p.identifier, p.icon, p.is_private, ip.added_at
		FROM initiative_projects ip
		JOIN projects p ON p.id = ip.project_id
		WHERE ip.initiative_id = ANY($1)
		ORDER BY ip.added_at ASC
	`, initIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var initID uuid.UUID
		var p InitiativeProjectSummary
		if err := rows.Scan(&initID, &p.ID, &p.Name, &p.Identifier, &p.Icon, &p.IsPrivate, &p.AddedAt); err != nil {
			return nil, err
		}
		if !allProjects {
			if _, ok := accessible[p.ID]; !ok {
				continue
			}
		}
		result[initID] = append(result[initID], p)
	}
	return result, rows.Err()
}

func (h *Handler) fetchInitiative(ctx context.Context, wsID, initID uuid.UUID, accessible map[uuid.UUID]struct{}, allProjects bool) (Initiative, error) {
	var item Initiative
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, name, description, color, status, lead_id,
		       TO_CHAR(start_date, 'YYYY-MM-DD'),
		       TO_CHAR(target_date, 'YYYY-MM-DD'),
		       position, created_by, created_at, updated_at
		FROM initiatives
		WHERE id = $1 AND workspace_id = $2
	`, initID, wsID).Scan(
		&item.ID, &item.WorkspaceID, &item.Name, &item.Description, &item.Color,
		&item.Status, &item.LeadID, &item.StartDate, &item.TargetDate,
		&item.Position, &item.CreatedBy, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Initiative{}, httpx.NotFound("initiative not found")
		}
		return Initiative{}, err
	}
	projMap, err := h.loadInitiativeProjects(ctx, []uuid.UUID{item.ID}, accessible, allProjects)
	if err != nil {
		return Initiative{}, err
	}
	if projs := projMap[item.ID]; projs != nil {
		item.Projects = projs
	} else {
		item.Projects = make([]InitiativeProjectSummary, 0)
	}
	return item, nil
}

func (h *Handler) ListInitiatives(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	if statusFilter != "" && !validInitiativeStatus(statusFilter) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid initiative status filter"))
		return
	}

	// Guests only see initiatives that contain at least one project they can access; apply that
	// in SQL so the LIMIT counts only visible rows.
	guestOnly := wsRole == auth.RoleGuest
	accessibleIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		accessibleIDs = append(accessibleIDs, pid)
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, name, description, color, status, lead_id,
		       TO_CHAR(start_date, 'YYYY-MM-DD'),
		       TO_CHAR(target_date, 'YYYY-MM-DD'),
		       position, created_by, created_at, updated_at
		FROM initiatives
		WHERE workspace_id = $1 AND ($2 = '' OR status = $2)
		  AND ($3::bool = FALSE OR EXISTS (
		        SELECT 1 FROM initiative_projects ip
		        WHERE ip.initiative_id = initiatives.id AND ip.project_id = ANY($4::uuid[])
		  ))
		ORDER BY position ASC, created_at DESC
		LIMIT 500
	`, wsID, statusFilter, guestOnly, accessibleIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Initiative, 0)
	initIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var item Initiative
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.Name, &item.Description, &item.Color,
			&item.Status, &item.LeadID, &item.StartDate, &item.TargetDate,
			&item.Position, &item.CreatedBy, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		item.Projects = make([]InitiativeProjectSummary, 0)
		items = append(items, item)
		initIDs = append(initIDs, item.ID)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	projMap, err := h.loadInitiativeProjects(r.Context(), initIDs, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if wsRole == auth.RoleGuest {
		filtered := make([]Initiative, 0, len(items))
		for _, item := range items {
			if projs := projMap[item.ID]; len(projs) > 0 {
				item.Projects = projs
				filtered = append(filtered, item)
			}
		}
		httpx.WriteJSON(w, http.StatusOK, filtered)
		return
	}

	for i := range items {
		if projs := projMap[items[i].ID]; projs != nil {
			items[i].Projects = projs
		}
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) GetInitiative(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	initID, err := httpx.ParseUUIDParam(r, "initiativeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	item, err := h.fetchInitiative(r.Context(), wsID, initID, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest && len(item.Projects) == 0 {
		httpx.WriteError(w, httpx.NotFound("initiative not found"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, item)
}

func (h *Handler) CreateInitiative(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create initiatives"))
		return
	}

	var req createInitiativeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	if len(req.Description) > 10000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
		return
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "planned"
	}
	if !validInitiativeStatus(status) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid initiative status"))
		return
	}
	color, err := normalizeColor(req.Color, "#3f76ff")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	startDate, err := parseDatePtr(req.StartDate, "start_date")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetDate, err := parseDatePtr(req.TargetDate, "target_date")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateDateRange(startDate, targetDate); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.LeadID != nil {
		ok, err := h.userInWorkspace(r.Context(), wsID, *req.LeadID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !ok {
			httpx.WriteError(w, httpx.BadRequest("INVALID_LEAD", "lead_id must belong to this workspace"))
			return
		}
	}

	projectIDs := make([]uuid.UUID, 0, len(req.ProjectIDs))
	if len(req.ProjectIDs) > 100 {
		httpx.WriteError(w, httpx.BadRequest("TOO_MANY_PROJECTS", "cannot attach more than 100 projects at once"))
		return
	}
	seen := make(map[uuid.UUID]struct{}, len(req.ProjectIDs))
	for _, rawPID := range req.ProjectIDs {
		pid, parseErr := uuid.Parse(strings.TrimSpace(rawPID))
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT_ID", "invalid project_id in project_ids"))
			return
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		access, accErr := auth.GetProjectAccess(r.Context(), h.db, wsID, pid, principal.UserID)
		if accErr != nil {
			httpx.WriteError(w, accErr)
			return
		}
		if !access.CanRead {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		projectIDs = append(projectIDs, pid)
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lastPos *string
	if err := tx.QueryRow(ctx, `
		SELECT MAX(position) FROM initiatives WHERE workspace_id = $1
	`, wsID).Scan(&lastPos); err != nil {
		httpx.WriteError(w, err)
		return
	}
	prev := ""
	if lastPos != nil {
		prev = *lastPos
	}
	pos := issue.PositionBetween(prev, "")

	initID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO initiatives (id, workspace_id, name, description, color, status, lead_id, start_date, target_date, position, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::date, $9::date, $10, $11)
	`, initID, wsID, name, req.Description, color, status, req.LeadID, startDate, targetDate, pos, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	for _, pid := range projectIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO initiative_projects (initiative_id, project_id)
			VALUES ($1, $2)
			ON CONFLICT (initiative_id, project_id) DO NOTHING
		`, initID, pid); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchInitiative(ctx, wsID, initID, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "initiative.created", wsID, nil, &initID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateInitiative(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	initID, err := httpx.ParseUUIDParam(r, "initiativeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update initiatives"))
		return
	}

	var req updateInitiativeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		curName, curDesc, curColor, curStatus, curPos string
		curLead                                       *uuid.UUID
		curStart, curTarget                           *string
	)
	err = tx.QueryRow(ctx, `
		SELECT name, description, color, status, lead_id,
		       TO_CHAR(start_date, 'YYYY-MM-DD'),
		       TO_CHAR(target_date, 'YYYY-MM-DD'),
		       position
		FROM initiatives
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, initID, wsID).Scan(&curName, &curDesc, &curColor, &curStatus, &curLead, &curStart, &curTarget, &curPos)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("initiative not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len(name) > 200 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
			return
		}
		curName = name
	}
	if req.Description != nil {
		if len(*req.Description) > 10000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
			return
		}
		curDesc = *req.Description
	}
	if req.Color != nil {
		color, colorErr := normalizeColor(*req.Color, curColor)
		if colorErr != nil {
			httpx.WriteError(w, colorErr)
			return
		}
		curColor = color
	}
	if req.Status != nil {
		status := strings.TrimSpace(*req.Status)
		if !validInitiativeStatus(status) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid initiative status"))
			return
		}
		curStatus = status
	}
	if req.LeadID.set {
		if req.LeadID.value != nil {
			ok, err := h.userInWorkspace(ctx, wsID, *req.LeadID.value)
			if err != nil {
				httpx.WriteError(w, err)
				return
			}
			if !ok {
				httpx.WriteError(w, httpx.BadRequest("INVALID_LEAD", "lead_id must belong to this workspace"))
				return
			}
		}
		curLead = req.LeadID.value
	}
	if req.StartDate.set {
		d, parseErr := parseDatePtr(req.StartDate.value, "start_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curStart = d
	}
	if req.TargetDate.set {
		d, parseErr := parseDatePtr(req.TargetDate.value, "target_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curTarget = d
	}
	if err := validateDateRange(curStart, curTarget); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Position != nil {
		pos := strings.TrimSpace(*req.Position)
		if pos != "" && len(pos) <= 64 {
			curPos = pos
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE initiatives
		SET name = $1, description = $2, color = $3, status = $4, lead_id = $5,
		    start_date = $6::date, target_date = $7::date, position = $8, updated_at = NOW()
		WHERE id = $9 AND workspace_id = $10
	`, curName, curDesc, curColor, curStatus, curLead, curStart, curTarget, curPos, initID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchInitiative(ctx, wsID, initID, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "initiative.updated", wsID, nil, &initID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteInitiative(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	initID, err := httpx.ParseUUIDParam(r, "initiativeId")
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
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete initiatives"))
		return
	}

	var createdBy *uuid.UUID
	err = h.db.QueryRow(r.Context(), `
		SELECT created_by FROM initiatives WHERE id = $1 AND workspace_id = $2
	`, initID, wsID).Scan(&createdBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("initiative not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !auth.IsWorkspaceManager(wsRole) && (createdBy == nil || *createdBy != principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace managers or the creator can delete this initiative"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM initiatives WHERE id = $1 AND workspace_id = $2
	`, initID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "initiative.deleted", wsID, nil, &initID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": initID})
}

func (h *Handler) AttachInitiativeProject(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	initID, err := httpx.ParseUUIDParam(r, "initiativeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions"))
		return
	}

	var req attachProjectRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := uuid.Parse(strings.TrimSpace(req.ProjectID))
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT_ID", "invalid project_id"))
		return
	}
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanWrite && !auth.IsWorkspaceManager(wsRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions on project"))
		return
	}
	if access.IsArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM initiatives WHERE id = $1 AND workspace_id = $2)
	`, initID, wsID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("initiative not found"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO initiative_projects (initiative_id, project_id)
		VALUES ($1, $2)
		ON CONFLICT (initiative_id, project_id) DO NOTHING
	`, initID, projID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchInitiative(r.Context(), wsID, initID, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "initiative.updated", wsID, &projID, &initID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DetachInitiativeProject(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	initID, err := httpx.ParseUUIDParam(r, "initiativeId")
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
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions"))
		return
	}
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanWrite && !auth.IsWorkspaceManager(wsRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions on project"))
		return
	}
	if access.IsArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM initiatives WHERE id = $1 AND workspace_id = $2)
	`, initID, wsID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("initiative not found"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM initiative_projects WHERE initiative_id = $1 AND project_id = $2
	`, initID, projID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchInitiative(r.Context(), wsID, initID, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "initiative.updated", wsID, &projID, &initID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}
