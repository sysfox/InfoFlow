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
	"github.com/jackc/pgx/v5"
)

// --- Milestones ---

type Milestone struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   uuid.UUID  `json:"project_id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	TargetDate  *string    `json:"target_date"`
	CompletedAt *time.Time `json:"completed_at"`
	CreatedBy   *uuid.UUID `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func validMilestoneStatus(s string) bool {
	return s == "open" || s == "achieved" || s == "missed"
}

type createMilestoneRequest struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	TargetDate  *string `json:"target_date"`
}

type updateMilestoneRequest struct {
	Name        *string        `json:"name"`
	Description *string        `json:"description"`
	Status      *string        `json:"status"`
	TargetDate  optionalString `json:"target_date"`
}

func (h *Handler) fetchMilestone(ctx context.Context, wsID, projID, milestoneID uuid.UUID) (Milestone, error) {
	var m Milestone
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, name, description, status,
		       TO_CHAR(target_date, 'YYYY-MM-DD'), completed_at, created_by, created_at, updated_at
		FROM milestones
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, milestoneID, projID, wsID).Scan(
		&m.ID, &m.WorkspaceID, &m.ProjectID, &m.Name, &m.Description, &m.Status,
		&m.TargetDate, &m.CompletedAt, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Milestone{}, httpx.NotFound("milestone not found")
		}
		return Milestone{}, err
	}
	return m, nil
}

func (h *Handler) ListMilestones(w http.ResponseWriter, r *http.Request) {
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
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, name, description, status,
		       TO_CHAR(target_date, 'YYYY-MM-DD'), completed_at, created_by, created_at, updated_at
		FROM milestones
		WHERE workspace_id = $1 AND project_id = $2
		ORDER BY target_date ASC NULLS LAST, created_at ASC
		LIMIT 500
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Milestone, 0)
	for rows.Next() {
		var m Milestone
		if err := rows.Scan(
			&m.ID, &m.WorkspaceID, &m.ProjectID, &m.Name, &m.Description, &m.Status,
			&m.TargetDate, &m.CompletedAt, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreateMilestone(w http.ResponseWriter, r *http.Request) {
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create milestones"))
		return
	}

	var req createMilestoneRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	if len(req.Description) > 5000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
		return
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "open"
	}
	if !validMilestoneStatus(status) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be open, achieved, or missed"))
		return
	}
	targetDate, err := parseDatePtr(req.TargetDate, "target_date")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var completedAt *time.Time
	if status == "achieved" {
		now := time.Now().UTC()
		completedAt = &now
	}

	mID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO milestones (id, workspace_id, project_id, name, description, status, target_date, completed_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7::date, $8, $9)
	`, mID, wsID, projID, name, req.Description, status, targetDate, completedAt, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchMilestone(r.Context(), wsID, projID, mID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "milestone.created", wsID, &projID, &mID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateMilestone(w http.ResponseWriter, r *http.Request) {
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
	mID, err := httpx.ParseUUIDParam(r, "milestoneId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update milestones"))
		return
	}

	var req updateMilestoneRequest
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
		curName, curDesc, curStatus string
		curTarget                   *string
		curCompletedAt              *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT name, description, status, TO_CHAR(target_date, 'YYYY-MM-DD'), completed_at
		FROM milestones
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, mID, projID, wsID).Scan(&curName, &curDesc, &curStatus, &curTarget, &curCompletedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("milestone not found"))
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
		if len(*req.Description) > 5000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
			return
		}
		curDesc = *req.Description
	}
	if req.Status != nil {
		status := strings.TrimSpace(*req.Status)
		if !validMilestoneStatus(status) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be open, achieved, or missed"))
			return
		}
		if status == "achieved" && curCompletedAt == nil {
			now := time.Now().UTC()
			curCompletedAt = &now
		} else if status != "achieved" {
			curCompletedAt = nil
		}
		curStatus = status
	}
	if req.TargetDate.set {
		d, parseErr := parseDatePtr(req.TargetDate.value, "target_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curTarget = d
	}

	if _, err := tx.Exec(ctx, `
		UPDATE milestones
		SET name = $1, description = $2, status = $3, target_date = $4::date, completed_at = $5, updated_at = NOW()
		WHERE id = $6 AND project_id = $7 AND workspace_id = $8
	`, curName, curDesc, curStatus, curTarget, curCompletedAt, mID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchMilestone(ctx, wsID, projID, mID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "milestone.updated", wsID, &projID, &mID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteMilestone(w http.ResponseWriter, r *http.Request) {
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
	mID, err := httpx.ParseUUIDParam(r, "milestoneId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete milestones"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM milestones WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, mID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("milestone not found"))
		return
	}
	h.publish(r.Context(), "milestone.deleted", wsID, &projID, &mID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": mID})
}

// --- Project Updates ---

type ProjectUpdate struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   uuid.UUID  `json:"project_id"`
	AuthorID    *uuid.UUID `json:"author_id"`
	AuthorName  string     `json:"author_name"`
	Health      string     `json:"health"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func validHealth(h string) bool {
	return h == "on_track" || h == "at_risk" || h == "off_track"
}

type createUpdateRequest struct {
	Health string `json:"health"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

type updateProjectUpdateRequest struct {
	Health *string `json:"health"`
	Title  *string `json:"title"`
	Body   *string `json:"body"`
}

func (h *Handler) fetchProjectUpdate(ctx context.Context, wsID, projID, updateID uuid.UUID) (ProjectUpdate, error) {
	var u ProjectUpdate
	err := h.db.QueryRow(ctx, `
		SELECT pu.id, pu.workspace_id, pu.project_id, pu.author_id, COALESCE(usr.name, ''),
		       pu.health, pu.title, pu.body, pu.created_at, pu.updated_at
		FROM project_updates pu
		LEFT JOIN users usr ON usr.id = pu.author_id
		WHERE pu.id = $1 AND pu.project_id = $2 AND pu.workspace_id = $3
	`, updateID, projID, wsID).Scan(
		&u.ID, &u.WorkspaceID, &u.ProjectID, &u.AuthorID, &u.AuthorName,
		&u.Health, &u.Title, &u.Body, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProjectUpdate{}, httpx.NotFound("project update not found")
		}
		return ProjectUpdate{}, err
	}
	return u, nil
}

func (h *Handler) ListProjectUpdates(w http.ResponseWriter, r *http.Request) {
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
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	limit, offset := httpx.ParsePagination(r, 30, 100)

	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*) FROM project_updates WHERE workspace_id = $1 AND project_id = $2
	`, wsID, projID).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT pu.id, pu.workspace_id, pu.project_id, pu.author_id, COALESCE(usr.name, ''),
		       pu.health, pu.title, pu.body, pu.created_at, pu.updated_at
		FROM project_updates pu
		LEFT JOIN users usr ON usr.id = pu.author_id
		WHERE pu.workspace_id = $1 AND pu.project_id = $2
		ORDER BY pu.created_at DESC
		LIMIT $3 OFFSET $4
	`, wsID, projID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]ProjectUpdate, 0)
	for rows.Next() {
		var u ProjectUpdate
		if err := rows.Scan(
			&u.ID, &u.WorkspaceID, &u.ProjectID, &u.AuthorID, &u.AuthorName,
			&u.Health, &u.Title, &u.Body, &u.CreatedAt, &u.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, u)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

func (h *Handler) CreateProjectUpdate(w http.ResponseWriter, r *http.Request) {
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to post project updates"))
		return
	}

	var req createUpdateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	health := strings.TrimSpace(req.Health)
	if health == "" {
		health = "on_track"
	}
	if !validHealth(health) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_HEALTH", "health must be on_track, at_risk, or off_track"))
		return
	}
	title := strings.TrimSpace(req.Title)
	if len(title) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title exceeds maximum length"))
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" || len(body) > 20000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 20000 characters"))
		return
	}

	updateID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO project_updates (id, workspace_id, project_id, author_id, health, title, body)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, updateID, wsID, projID, principal.UserID, health, title, body); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchProjectUpdate(r.Context(), wsID, projID, updateID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "project_update.created", wsID, &projID, &updateID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateProjectUpdate(w http.ResponseWriter, r *http.Request) {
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
	updateID, err := httpx.ParseUUIDParam(r, "updateId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions"))
		return
	}

	var req updateProjectUpdateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var (
		authorID                    *uuid.UUID
		curHealth, curTitle, curBody string
	)
	err = h.db.QueryRow(r.Context(), `
		SELECT author_id, health, title, body
		FROM project_updates
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, updateID, projID, wsID).Scan(&authorID, &curHealth, &curTitle, &curBody)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project update not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin && (authorID == nil || *authorID != principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or project admin can edit this update"))
		return
	}

	if req.Health != nil {
		health := strings.TrimSpace(*req.Health)
		if !validHealth(health) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_HEALTH", "health must be on_track, at_risk, or off_track"))
			return
		}
		curHealth = health
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if len(title) > 200 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title exceeds maximum length"))
			return
		}
		curTitle = title
	}
	if req.Body != nil {
		body := strings.TrimSpace(*req.Body)
		if body == "" || len(body) > 20000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 20000 characters"))
			return
		}
		curBody = body
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE project_updates
		SET health = $1, title = $2, body = $3, updated_at = NOW()
		WHERE id = $4 AND project_id = $5 AND workspace_id = $6
	`, curHealth, curTitle, curBody, updateID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchProjectUpdate(r.Context(), wsID, projID, updateID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "project_update.updated", wsID, &projID, &updateID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteProjectUpdate(w http.ResponseWriter, r *http.Request) {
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
	updateID, err := httpx.ParseUUIDParam(r, "updateId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions"))
		return
	}

	var authorID *uuid.UUID
	err = h.db.QueryRow(r.Context(), `
		SELECT author_id FROM project_updates
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, updateID, projID, wsID).Scan(&authorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project update not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin && (authorID == nil || *authorID != principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or project admin can delete this update"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM project_updates WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, updateID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "project_update.deleted", wsID, &projID, &updateID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": updateID})
}

// --- Hill Chart Dots ---

type HillChartDot struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   uuid.UUID  `json:"project_id"`
	CycleID     *uuid.UUID `json:"cycle_id"`
	ModuleID    *uuid.UUID `json:"module_id"`
	IssueID     *uuid.UUID `json:"issue_id"`
	Label       string     `json:"label"`
	Color       string     `json:"color"`
	PositionPct int        `json:"position_pct"`
	Note        string     `json:"note"`
	UpdatedBy   *uuid.UUID `json:"updated_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type createHillDotRequest struct {
	CycleID     *uuid.UUID `json:"cycle_id"`
	ModuleID    *uuid.UUID `json:"module_id"`
	IssueID     *uuid.UUID `json:"issue_id"`
	Label       string     `json:"label"`
	Color       string     `json:"color"`
	PositionPct int        `json:"position_pct"`
	Note        string     `json:"note"`
}

type updateHillDotRequest struct {
	Label       *string      `json:"label"`
	Color       *string      `json:"color"`
	PositionPct *int         `json:"position_pct"`
	Note        *string      `json:"note"`
	CycleID     optionalUUID `json:"cycle_id"`
	ModuleID    optionalUUID `json:"module_id"`
	IssueID     optionalUUID `json:"issue_id"`
}

func (h *Handler) validateHillDotRefs(ctx context.Context, projID uuid.UUID, cycleID, moduleID, issueID *uuid.UUID) error {
	if cycleID != nil {
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)`, *cycleID, projID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.BadRequest("INVALID_CYCLE", "cycle_id not found in project")
		}
	}
	if moduleID != nil {
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM modules WHERE id = $1 AND project_id = $2)`, *moduleID, projID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.BadRequest("INVALID_MODULE", "module_id not found in project")
		}
	}
	if issueID != nil {
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM issues WHERE id = $1 AND project_id = $2)`, *issueID, projID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.BadRequest("INVALID_ISSUE", "issue_id not found in project")
		}
	}
	return nil
}

func (h *Handler) fetchHillDot(ctx context.Context, wsID, projID, dotID uuid.UUID) (HillChartDot, error) {
	var d HillChartDot
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, cycle_id, module_id, issue_id,
		       label, color, position_pct, note, updated_by, created_at, updated_at
		FROM hill_chart_dots
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, dotID, projID, wsID).Scan(
		&d.ID, &d.WorkspaceID, &d.ProjectID, &d.CycleID, &d.ModuleID, &d.IssueID,
		&d.Label, &d.Color, &d.PositionPct, &d.Note, &d.UpdatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return HillChartDot{}, httpx.NotFound("hill chart dot not found")
		}
		return HillChartDot{}, err
	}
	return d, nil
}

func (h *Handler) ListHillChartDots(w http.ResponseWriter, r *http.Request) {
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
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	cycleID, err := parseQueryUUID(r, "cycle_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	moduleID, err := parseQueryUUID(r, "module_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, cycle_id, module_id, issue_id,
		       label, color, position_pct, note, updated_by, created_at, updated_at
		FROM hill_chart_dots
		WHERE workspace_id = $1 AND project_id = $2
		  AND ($3::uuid IS NULL OR cycle_id = $3::uuid)
		  AND ($4::uuid IS NULL OR module_id = $4::uuid)
		ORDER BY created_at ASC
		LIMIT 500
	`, wsID, projID, cycleID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]HillChartDot, 0)
	for rows.Next() {
		var d HillChartDot
		if err := rows.Scan(
			&d.ID, &d.WorkspaceID, &d.ProjectID, &d.CycleID, &d.ModuleID, &d.IssueID,
			&d.Label, &d.Color, &d.PositionPct, &d.Note, &d.UpdatedBy, &d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreateHillChartDot(w http.ResponseWriter, r *http.Request) {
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create hill chart dots"))
		return
	}

	var req createHillDotRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" || len(label) > 120 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL", "label must be between 1 and 120 characters"))
		return
	}
	if req.PositionPct < 0 || req.PositionPct > 100 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position_pct must be between 0 and 100"))
		return
	}
	if len(req.Note) > 2000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
		return
	}
	color, err := normalizeColor(req.Color, "#3f76ff")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.validateHillDotRefs(r.Context(), projID, req.CycleID, req.ModuleID, req.IssueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	dotID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO hill_chart_dots (id, workspace_id, project_id, cycle_id, module_id, issue_id, label, color, position_pct, note, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, dotID, wsID, projID, req.CycleID, req.ModuleID, req.IssueID, label, color, req.PositionPct, req.Note, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchHillDot(r.Context(), wsID, projID, dotID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "hill_chart.updated", wsID, &projID, &dotID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateHillChartDot(w http.ResponseWriter, r *http.Request) {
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
	dotID, err := httpx.ParseUUIDParam(r, "dotId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update hill chart dots"))
		return
	}

	var req updateHillDotRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	cur, err := h.fetchHillDot(r.Context(), wsID, projID, dotID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.Label != nil {
		label := strings.TrimSpace(*req.Label)
		if label == "" || len(label) > 120 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL", "label must be between 1 and 120 characters"))
			return
		}
		cur.Label = label
	}
	if req.Color != nil {
		color, colorErr := normalizeColor(*req.Color, cur.Color)
		if colorErr != nil {
			httpx.WriteError(w, colorErr)
			return
		}
		cur.Color = color
	}
	if req.PositionPct != nil {
		if *req.PositionPct < 0 || *req.PositionPct > 100 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position_pct must be between 0 and 100"))
			return
		}
		cur.PositionPct = *req.PositionPct
	}
	if req.Note != nil {
		if len(*req.Note) > 2000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
			return
		}
		cur.Note = *req.Note
	}
	if req.CycleID.set {
		cur.CycleID = req.CycleID.value
	}
	if req.ModuleID.set {
		cur.ModuleID = req.ModuleID.value
	}
	if req.IssueID.set {
		cur.IssueID = req.IssueID.value
	}
	if err := h.validateHillDotRefs(r.Context(), projID, cur.CycleID, cur.ModuleID, cur.IssueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE hill_chart_dots
		SET cycle_id = $1, module_id = $2, issue_id = $3, label = $4, color = $5,
		    position_pct = $6, note = $7, updated_by = $8, updated_at = NOW()
		WHERE id = $9 AND project_id = $10 AND workspace_id = $11
	`, cur.CycleID, cur.ModuleID, cur.IssueID, cur.Label, cur.Color, cur.PositionPct, cur.Note, principal.UserID, dotID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchHillDot(r.Context(), wsID, projID, dotID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "hill_chart.updated", wsID, &projID, &dotID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteHillChartDot(w http.ResponseWriter, r *http.Request) {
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
	dotID, err := httpx.ParseUUIDParam(r, "dotId")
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
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete hill chart dots"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM hill_chart_dots WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, dotID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("hill chart dot not found"))
		return
	}
	h.publish(r.Context(), "hill_chart.updated", wsID, &projID, &dotID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": dotID})
}
