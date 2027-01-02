package cycle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
	"github.com/infoflow/infoflow/backend/internal/db"
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

type Cycle struct {
	ID              uuid.UUID `json:"id"`
	ProjectID       uuid.UUID `json:"project_id"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	StartDate       *string   `json:"start_date"`
	EndDate         *string   `json:"end_date"`
	Status          string    `json:"status"`
	CreatedBy       uuid.UUID `json:"created_by"`
	TotalIssues     int64     `json:"total_issues"`
	CompletedIssues int64     `json:"completed_issues"`
	StartedIssues   int64     `json:"started_issues"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type optionalString struct {
	set   bool
	value *string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.value = &s
	return nil
}

type createRequest struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	StartDate   *string `json:"start_date"`
	EndDate     *string `json:"end_date"`
	Status      string  `json:"status"`
}

type updateRequest struct {
	Name        *string        `json:"name"`
	Description *string        `json:"description"`
	StartDate   optionalString `json:"start_date"`
	EndDate     optionalString `json:"end_date"`
	Status      *string        `json:"status"`
}

func validStatus(s string) bool {
	switch s {
	case "upcoming", "active", "completed":
		return true
	default:
		return false
	}
}

func parseDatePtr(raw *string, field string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return nil, httpx.BadRequest("INVALID_DATE", field+" must be in YYYY-MM-DD format")
	}
	return &trimmed, nil
}

func validateDateRange(start, end *string) error {
	if start != nil && end != nil && *end < *start {
		return httpx.BadRequest("INVALID_DATE_RANGE", "end_date must be on or after start_date")
	}
	return nil
}

const cycleSelectSQL = `
	SELECT c.id, c.project_id, c.name, c.description,
	       TO_CHAR(c.start_date, 'YYYY-MM-DD'),
	       TO_CHAR(c.end_date, 'YYYY-MM-DD'),
	       c.status, c.created_by,
	       COUNT(ci.issue_id) AS total_issues,
	       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'completed') AS completed_issues,
	       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'started') AS started_issues,
	       c.created_at, c.updated_at
	FROM cycles c
	LEFT JOIN cycle_issues ci ON ci.cycle_id = c.id
	LEFT JOIN issues i ON i.id = ci.issue_id
	LEFT JOIN states s ON s.id = i.state_id
`

func scanCycle(row pgx.Row) (Cycle, error) {
	var c Cycle
	err := row.Scan(
		&c.ID, &c.ProjectID, &c.Name, &c.Description,
		&c.StartDate, &c.EndDate, &c.Status, &c.CreatedBy,
		&c.TotalIssues, &c.CompletedIssues, &c.StartedIssues,
		&c.CreatedAt, &c.UpdatedAt,
	)
	return c, err
}

func (h *Handler) fetchCycle(ctx context.Context, projID, cycleID uuid.UUID) (Cycle, error) {
	row := h.db.QueryRow(ctx, cycleSelectSQL+`
		WHERE c.id = $1 AND c.project_id = $2
		GROUP BY c.id
	`, cycleID, projID)
	c, err := scanCycle(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Cycle{}, httpx.NotFound("cycle not found")
		}
		return Cycle{}, err
	}
	return c, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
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

	rows, err := h.db.Query(r.Context(), cycleSelectSQL+`
		WHERE c.project_id = $1
		GROUP BY c.id
		ORDER BY c.start_date ASC NULLS LAST, c.created_at DESC
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Cycle, 0)
	for rows.Next() {
		c, scanErr := scanCycle(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, c)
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create cycles"))
		return
	}

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "upcoming"
	}
	if !validStatus(status) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be one of upcoming, active, completed"))
		return
	}
	startDate, err := parseDatePtr(req.StartDate, "start_date")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	endDate, err := parseDatePtr(req.EndDate, "end_date")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateDateRange(startDate, endDate); err != nil {
		httpx.WriteError(w, err)
		return
	}

	cycleID := id.New()
	_, err = h.db.Exec(r.Context(), `
		INSERT INTO cycles (id, project_id, name, description, start_date, end_date, status, created_by)
		VALUES ($1, $2, $3, $4, $5::date, $6::date, $7, $8)
	`, cycleID, projID, name, req.Description, startDate, endDate, status, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchCycle(r.Context(), projID, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "cycle.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusCreated, created)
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	c, err := h.fetchCycle(r.Context(), projID, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update cycles"))
		return
	}

	var req updateRequest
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
		curName        string
		curDescription string
		curStartDate   *string
		curEndDate     *string
		curStatus      string
	)
	err = tx.QueryRow(ctx, `
		SELECT name, description,
		       TO_CHAR(start_date, 'YYYY-MM-DD'),
		       TO_CHAR(end_date, 'YYYY-MM-DD'),
		       status
		FROM cycles
		WHERE id = $1 AND project_id = $2
		FOR UPDATE
	`, cycleID, projID).Scan(&curName, &curDescription, &curStartDate, &curEndDate, &curStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("cycle not found"))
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
		curDescription = *req.Description
	}
	if req.Status != nil {
		status := strings.TrimSpace(*req.Status)
		if !validStatus(status) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be one of upcoming, active, completed"))
			return
		}
		curStatus = status
	}
	if req.StartDate.set {
		d, parseErr := parseDatePtr(req.StartDate.value, "start_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curStartDate = d
	}
	if req.EndDate.set {
		d, parseErr := parseDatePtr(req.EndDate.value, "end_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curEndDate = d
	}
	if err := validateDateRange(curStartDate, curEndDate); err != nil {
		httpx.WriteError(w, err)
		return
	}

	_, err = tx.Exec(ctx, `
		UPDATE cycles
		SET name = $1, description = $2, start_date = $3::date, end_date = $4::date,
		    status = $5, updated_at = NOW()
		WHERE id = $6 AND project_id = $7
	`, curName, curDescription, curStartDate, curEndDate, curStatus, cycleID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchCycle(ctx, projID, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "cycle.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete cycles"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM cycles WHERE id = $1 AND project_id = $2
	`, cycleID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("cycle not found"))
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "cycle.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": cycleID})
}

func (h *Handler) AddIssue(w http.ResponseWriter, r *http.Request) {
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify cycle issues"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)
	`, cycleID, projID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("cycle not found"))
		return
	}

	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("issue not found in project"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO cycle_issues (cycle_id, issue_id)
		VALUES ($1, $2)
		ON CONFLICT (cycle_id, issue_id) DO NOTHING
	`, cycleID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchCycle(r.Context(), projID, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "cycle.issue_added",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) RemoveIssue(w http.ResponseWriter, r *http.Request) {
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify cycle issues"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)
	`, cycleID, projID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("cycle not found"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM cycle_issues WHERE cycle_id = $1 AND issue_id = $2
	`, cycleID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchCycle(r.Context(), projID, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "cycle.issue_removed",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

type rolloverRequest struct {
	TargetCycleID string `json:"target_cycle_id"`
}

type rolloverResponse struct {
	MovedCount    int64     `json:"moved_count"`
	TargetCycleID uuid.UUID `json:"target_cycle_id"`
}

const cycleRolloverSQL = `
	WITH moved AS (
		DELETE FROM cycle_issues ci
		USING issues i, states s
		WHERE ci.cycle_id = $1
		  AND ci.issue_id = i.id
		  AND i.project_id = $3
		  AND i.state_id = s.id
		  AND s.state_group NOT IN ('completed', 'cancelled')
		RETURNING ci.issue_id
	),
	inserted AS (
		INSERT INTO cycle_issues (cycle_id, issue_id)
		SELECT $2, issue_id FROM moved
		ON CONFLICT (cycle_id, issue_id) DO NOTHING
		RETURNING issue_id
	)
	SELECT COUNT(*) FROM moved
`

func parseRolloverTarget(sourceCycleID uuid.UUID, rawTarget string) (uuid.UUID, error) {
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" {
		return uuid.Nil, httpx.BadRequest("INVALID_TARGET_CYCLE", "target_cycle_id is required")
	}
	targetID, err := uuid.Parse(trimmed)
	if err != nil {
		return uuid.Nil, httpx.BadRequest("INVALID_TARGET_CYCLE", "target_cycle_id must be a valid UUID")
	}
	if targetID == sourceCycleID {
		return uuid.Nil, httpx.BadRequest("INVALID_ROLLOVER", "target_cycle_id must differ from source cycle")
	}
	return targetID, nil
}

// Rollover atomically moves all incomplete issues (state_group NOT IN ('completed', 'cancelled'))
// from cycleId into target_cycle_id within the same non-archived project.
func (h *Handler) Rollover(w http.ResponseWriter, r *http.Request) {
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
	cycleID, err := httpx.ParseUUIDParam(r, "cycleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to rollover cycles"))
		return
	}

	var req rolloverRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetCycleID, err := parseRolloverTarget(cycleID, req.TargetCycleID)
	if err != nil {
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

	var isArchived bool
	if err := tx.QueryRow(ctx, `
		SELECT is_archived FROM projects WHERE id = $1 AND workspace_id = $2
	`, projID, wsID).Scan(&isArchived); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "cannot rollover cycles in an archived project"))
		return
	}

	var sourceExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)
	`, cycleID, projID).Scan(&sourceExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !sourceExists {
		httpx.WriteError(w, httpx.NotFound("source cycle not found"))
		return
	}

	var targetExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)
	`, targetCycleID, projID).Scan(&targetExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !targetExists {
		httpx.WriteError(w, httpx.NotFound("target cycle not found in project"))
		return
	}

	var movedCount int64
	if err := tx.QueryRow(ctx, cycleRolloverSQL, cycleID, targetCycleID, projID).Scan(&movedCount); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "cycle.rolled_over",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &cycleID,
	})
	httpx.WriteJSON(w, http.StatusOK, rolloverResponse{
		MovedCount:    movedCount,
		TargetCycleID: targetCycleID,
	})
}
