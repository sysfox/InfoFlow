package timelog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts Phase 2 time logging, personal planner blocks, and
// workspace team workload routes. Caller must apply authentication middleware.
func (h *Handler) RegisterRoutes(r chi.Router) {
	// Issue time logs & project summary
	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/time-logs", h.ListTimeLogs)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/time-logs", h.CreateTimeLog)
	r.Patch("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/time-logs/{logId}", h.UpdateTimeLog)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/time-logs/{logId}", h.DeleteTimeLog)
	r.Get("/workspaces/{wsId}/projects/{projId}/time-summary", h.ProjectTimeSummary)

	// Personal planner blocks (strictly caller-owned)
	r.Get("/workspaces/{wsId}/planner/blocks", h.ListPlannerBlocks)
	r.Post("/workspaces/{wsId}/planner/blocks", h.CreatePlannerBlock)
	r.Patch("/workspaces/{wsId}/planner/blocks/{blockId}", h.UpdatePlannerBlock)
	r.Delete("/workspaces/{wsId}/planner/blocks/{blockId}", h.DeletePlannerBlock)

	// Team workload aggregation
	r.Get("/workspaces/{wsId}/workload", h.WorkspaceWorkload)
}

func (h *Handler) publish(ctx context.Context, eventType string, wsID uuid.UUID, projID, entityID, targetUserID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:         eventType,
		WorkspaceID:  wsID,
		ProjectID:    projID,
		EntityID:     entityID,
		TargetUserID: targetUserID,
	})
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		o.value = nil
		return nil
	}
	u, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

func parseDateQuery(raw, field string) (*string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return nil, httpx.BadRequest("INVALID_DATE", field+" must be in YYYY-MM-DD format")
	}
	return &trimmed, nil
}

func isValidHexColor(c string) bool {
	if len(c) != 7 || c[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		b := c[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
			return false
		}
	}
	return true
}

// --- Issue Time Logs ---

type TimeLog struct {
	ID              uuid.UUID  `json:"id"`
	WorkspaceID     uuid.UUID  `json:"workspace_id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	IssueID         uuid.UUID  `json:"issue_id"`
	UserID          *uuid.UUID `json:"user_id"`
	UserName        string     `json:"user_name"`
	DurationMinutes int        `json:"duration_minutes"`
	LoggedDate      string     `json:"logged_date"`
	Note            string     `json:"note"`
	IsBillable      bool       `json:"is_billable"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type TimeLogListResponse struct {
	Items           []TimeLog `json:"items"`
	TotalMinutes    int64     `json:"total_minutes"`
	BillableMinutes int64     `json:"billable_minutes"`
}

type createTimeLogRequest struct {
	DurationMinutes int    `json:"duration_minutes"`
	LoggedDate      string `json:"logged_date"`
	Note            string `json:"note"`
	IsBillable      bool   `json:"is_billable"`
}

type updateTimeLogRequest struct {
	DurationMinutes *int    `json:"duration_minutes"`
	LoggedDate      *string `json:"logged_date"`
	Note            *string `json:"note"`
	IsBillable      *bool   `json:"is_billable"`
}

func (h *Handler) ensureIssueInProject(ctx context.Context, wsID, projID, issueID uuid.UUID) error {
	var exists bool
	if err := h.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("issue not found")
	}
	return nil
}

func (h *Handler) fetchTimeLog(ctx context.Context, wsID, projID, issueID, logID uuid.UUID) (TimeLog, error) {
	var l TimeLog
	err := h.db.QueryRow(ctx, `
		SELECT tl.id, tl.workspace_id, tl.project_id, tl.issue_id, tl.user_id, COALESCE(u.name, ''),
		       tl.duration_minutes, TO_CHAR(tl.logged_date, 'YYYY-MM-DD'),
		       tl.note, tl.is_billable, tl.created_at, tl.updated_at
		FROM issue_time_logs tl
		LEFT JOIN users u ON u.id = tl.user_id
		WHERE tl.id = $1 AND tl.issue_id = $2 AND tl.project_id = $3 AND tl.workspace_id = $4
	`, logID, issueID, projID, wsID).Scan(
		&l.ID, &l.WorkspaceID, &l.ProjectID, &l.IssueID, &l.UserID, &l.UserName,
		&l.DurationMinutes, &l.LoggedDate, &l.Note, &l.IsBillable, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TimeLog{}, httpx.NotFound("time log not found")
		}
		return TimeLog{}, err
	}
	return l, nil
}

func (h *Handler) ListTimeLogs(w http.ResponseWriter, r *http.Request) {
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
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureIssueInProject(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT tl.id, tl.workspace_id, tl.project_id, tl.issue_id, tl.user_id, COALESCE(u.name, ''),
		       tl.duration_minutes, TO_CHAR(tl.logged_date, 'YYYY-MM-DD'),
		       tl.note, tl.is_billable, tl.created_at, tl.updated_at
		FROM issue_time_logs tl
		LEFT JOIN users u ON u.id = tl.user_id
		WHERE tl.workspace_id = $1 AND tl.project_id = $2 AND tl.issue_id = $3
		ORDER BY tl.logged_date DESC, tl.created_at DESC
	`, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]TimeLog, 0)
	var totalMins, billableMins int64
	for rows.Next() {
		var l TimeLog
		if err := rows.Scan(
			&l.ID, &l.WorkspaceID, &l.ProjectID, &l.IssueID, &l.UserID, &l.UserName,
			&l.DurationMinutes, &l.LoggedDate, &l.Note, &l.IsBillable, &l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		totalMins += int64(l.DurationMinutes)
		if l.IsBillable {
			billableMins += int64(l.DurationMinutes)
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, TimeLogListResponse{
		Items:           items,
		TotalMinutes:    totalMins,
		BillableMinutes: billableMins,
	})
}

func (h *Handler) CreateTimeLog(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to log time"))
		return
	}
	if err := h.ensureIssueInProject(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createTimeLogRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.DurationMinutes < 1 || req.DurationMinutes > 14400 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DURATION", "duration_minutes must be between 1 and 14400"))
		return
	}
	loggedDate := strings.TrimSpace(req.LoggedDate)
	if loggedDate == "" {
		loggedDate = time.Now().UTC().Format("2006-01-02")
	} else if _, err := time.Parse("2006-01-02", loggedDate); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "logged_date must be in YYYY-MM-DD format"))
		return
	}
	if len(req.Note) > 2000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
		return
	}

	logID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO issue_time_logs (id, workspace_id, project_id, issue_id, user_id, duration_minutes, logged_date, note, is_billable)
		VALUES ($1, $2, $3, $4, $5, $6, $7::date, $8, $9)
	`, logID, wsID, projID, issueID, principal.UserID, req.DurationMinutes, loggedDate, req.Note, req.IsBillable); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchTimeLog(r.Context(), wsID, projID, issueID, logID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "time_log.created", wsID, &projID, &issueID, nil)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateTimeLog(w http.ResponseWriter, r *http.Request) {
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
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	logID, err := httpx.ParseUUIDParam(r, "logId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update time logs"))
		return
	}

	cur, err := h.fetchTimeLog(r.Context(), wsID, projID, issueID, logID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin && (cur.UserID == nil || *cur.UserID != principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or project admin can edit this time log"))
		return
	}

	var req updateTimeLogRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.DurationMinutes != nil {
		if *req.DurationMinutes < 1 || *req.DurationMinutes > 14400 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DURATION", "duration_minutes must be between 1 and 14400"))
			return
		}
		cur.DurationMinutes = *req.DurationMinutes
	}
	if req.LoggedDate != nil {
		d := strings.TrimSpace(*req.LoggedDate)
		if _, err := time.Parse("2006-01-02", d); err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "logged_date must be in YYYY-MM-DD format"))
			return
		}
		cur.LoggedDate = d
	}
	if req.Note != nil {
		if len(*req.Note) > 2000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
			return
		}
		cur.Note = *req.Note
	}
	if req.IsBillable != nil {
		cur.IsBillable = *req.IsBillable
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE issue_time_logs
		SET duration_minutes = $1, logged_date = $2::date, note = $3, is_billable = $4, updated_at = NOW()
		WHERE id = $5 AND issue_id = $6 AND project_id = $7 AND workspace_id = $8
	`, cur.DurationMinutes, cur.LoggedDate, cur.Note, cur.IsBillable, logID, issueID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchTimeLog(r.Context(), wsID, projID, issueID, logID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "time_log.updated", wsID, &projID, &issueID, nil)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteTimeLog(w http.ResponseWriter, r *http.Request) {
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
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	logID, err := httpx.ParseUUIDParam(r, "logId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete time logs"))
		return
	}

	cur, err := h.fetchTimeLog(r.Context(), wsID, projID, issueID, logID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanAdmin && (cur.UserID == nil || *cur.UserID != principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or project admin can delete this time log"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_time_logs
		WHERE id = $1 AND issue_id = $2 AND project_id = $3 AND workspace_id = $4
	`, logID, issueID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "time_log.deleted", wsID, &projID, &issueID, nil)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": logID})
}

type ProjectUserTimeSummary struct {
	UserID          *uuid.UUID `json:"user_id"`
	UserName        string     `json:"user_name"`
	TotalMinutes    int64      `json:"total_minutes"`
	BillableMinutes int64      `json:"billable_minutes"`
	EntryCount      int64      `json:"entry_count"`
}

type ProjectTimeSummaryResponse struct {
	ProjectID       uuid.UUID                `json:"project_id"`
	TotalMinutes    int64                    `json:"total_minutes"`
	BillableMinutes int64                    `json:"billable_minutes"`
	EntryCount      int64                    `json:"entry_count"`
	ByUser          []ProjectUserTimeSummary `json:"by_user"`
}

func (h *Handler) ProjectTimeSummary(w http.ResponseWriter, r *http.Request) {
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
	fromDate, err := parseDateQuery(r.URL.Query().Get("from"), "from")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	toDate, err := parseDateQuery(r.URL.Query().Get("to"), "to")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT tl.user_id, COALESCE(u.name, 'Unknown'),
		       SUM(tl.duration_minutes)::bigint,
		       COALESCE(SUM(tl.duration_minutes) FILTER (WHERE tl.is_billable), 0)::bigint,
		       COUNT(*)::bigint
		FROM issue_time_logs tl
		LEFT JOIN users u ON u.id = tl.user_id
		WHERE tl.workspace_id = $1 AND tl.project_id = $2
		  AND ($3::date IS NULL OR tl.logged_date >= $3::date)
		  AND ($4::date IS NULL OR tl.logged_date <= $4::date)
		GROUP BY tl.user_id, u.name
		ORDER BY SUM(tl.duration_minutes) DESC
	`, wsID, projID, fromDate, toDate)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	resp := ProjectTimeSummaryResponse{
		ProjectID: projID,
		ByUser:    make([]ProjectUserTimeSummary, 0),
	}
	for rows.Next() {
		var u ProjectUserTimeSummary
		if err := rows.Scan(&u.UserID, &u.UserName, &u.TotalMinutes, &u.BillableMinutes, &u.EntryCount); err != nil {
			httpx.WriteError(w, err)
			return
		}
		resp.TotalMinutes += u.TotalMinutes
		resp.BillableMinutes += u.BillableMinutes
		resp.EntryCount += u.EntryCount
		resp.ByUser = append(resp.ByUser, u)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// --- Personal Planner Blocks ---

type PlannerBlock struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	UserID      uuid.UUID  `json:"user_id"`
	IssueID     *uuid.UUID `json:"issue_id"`
	Title       string     `json:"title"`
	StartAt     time.Time  `json:"start_at"`
	EndAt       time.Time  `json:"end_at"`
	Color       string     `json:"color"`
	Note        string     `json:"note"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type createPlannerBlockRequest struct {
	IssueID *uuid.UUID `json:"issue_id"`
	Title   string     `json:"title"`
	StartAt time.Time  `json:"start_at"`
	EndAt   time.Time  `json:"end_at"`
	Color   string     `json:"color"`
	Note    string     `json:"note"`
}

type updatePlannerBlockRequest struct {
	IssueID optionalUUID `json:"issue_id"`
	Title   *string      `json:"title"`
	StartAt *time.Time   `json:"start_at"`
	EndAt   *time.Time   `json:"end_at"`
	Color   *string      `json:"color"`
	Note    *string      `json:"note"`
}

func (h *Handler) ensureIssueReadable(ctx context.Context, wsID, userID, issueID uuid.UUID) error {
	var projID uuid.UUID
	err := h.db.QueryRow(ctx, `
		SELECT project_id FROM issues WHERE id = $1 AND workspace_id = $2
	`, issueID, wsID).Scan(&projID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.BadRequest("INVALID_ISSUE", "issue_id not found in workspace")
		}
		return err
	}
	if _, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID); err != nil {
		return httpx.BadRequest("INVALID_ISSUE", "issue_id is not accessible")
	}
	return nil
}

func (h *Handler) fetchPlannerBlock(ctx context.Context, wsID, userID, blockID uuid.UUID) (PlannerBlock, error) {
	var b PlannerBlock
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, user_id, issue_id, title, start_at, end_at, color, note, created_at, updated_at
		FROM planner_blocks
		WHERE id = $1 AND workspace_id = $2 AND user_id = $3
	`, blockID, wsID, userID).Scan(
		&b.ID, &b.WorkspaceID, &b.UserID, &b.IssueID, &b.Title, &b.StartAt, &b.EndAt,
		&b.Color, &b.Note, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PlannerBlock{}, httpx.NotFound("planner block not found")
		}
		return PlannerBlock{}, err
	}
	return b, nil
}

func (h *Handler) ListPlannerBlocks(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var fromAt, toAt *time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		t, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TIME", "from must be RFC3339"))
			return
		}
		fromAt = &t
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
		t, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TIME", "to must be RFC3339"))
			return
		}
		toAt = &t
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, user_id, issue_id, title, start_at, end_at, color, note, created_at, updated_at
		FROM planner_blocks
		WHERE workspace_id = $1 AND user_id = $2
		  AND ($3::timestamptz IS NULL OR end_at > $3::timestamptz)
		  AND ($4::timestamptz IS NULL OR start_at < $4::timestamptz)
		ORDER BY start_at ASC
		LIMIT 1000
	`, wsID, principal.UserID, fromAt, toAt)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PlannerBlock, 0)
	for rows.Next() {
		var b PlannerBlock
		if err := rows.Scan(
			&b.ID, &b.WorkspaceID, &b.UserID, &b.IssueID, &b.Title, &b.StartAt, &b.EndAt,
			&b.Color, &b.Note, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreatePlannerBlock(w http.ResponseWriter, r *http.Request) {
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
	if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create planner blocks"))
		return
	}

	var req createPlannerBlockRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 200 characters"))
		return
	}
	if req.StartAt.IsZero() || req.EndAt.IsZero() || !req.EndAt.After(req.StartAt) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TIME_RANGE", "end_at must be after start_at"))
		return
	}
	if len(req.Note) > 2000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
		return
	}
	color := strings.TrimSpace(req.Color)
	if color == "" {
		color = "#3f76ff"
	} else if !isValidHexColor(color) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a #RRGGBB hex string"))
		return
	}
	if req.IssueID != nil {
		if err := h.ensureIssueReadable(r.Context(), wsID, principal.UserID, *req.IssueID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	blockID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO planner_blocks (id, workspace_id, user_id, issue_id, title, start_at, end_at, color, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, blockID, wsID, principal.UserID, req.IssueID, title, req.StartAt, req.EndAt, color, req.Note); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchPlannerBlock(r.Context(), wsID, principal.UserID, blockID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	uid := principal.UserID
	h.publish(r.Context(), "planner.updated", wsID, nil, &blockID, &uid)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdatePlannerBlock(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	blockID, err := httpx.ParseUUIDParam(r, "blockId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions"))
		return
	}

	cur, err := h.fetchPlannerBlock(r.Context(), wsID, principal.UserID, blockID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updatePlannerBlockRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || len(title) > 200 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 200 characters"))
			return
		}
		cur.Title = title
	}
	if req.StartAt != nil {
		cur.StartAt = *req.StartAt
	}
	if req.EndAt != nil {
		cur.EndAt = *req.EndAt
	}
	if !cur.EndAt.After(cur.StartAt) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TIME_RANGE", "end_at must be after start_at"))
		return
	}
	if req.Color != nil {
		c := strings.TrimSpace(*req.Color)
		if !isValidHexColor(c) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COLOR", "color must be a #RRGGBB hex string"))
			return
		}
		cur.Color = c
	}
	if req.Note != nil {
		if len(*req.Note) > 2000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NOTE", "note exceeds maximum length"))
			return
		}
		cur.Note = *req.Note
	}
	if req.IssueID.set {
		if req.IssueID.value != nil {
			if err := h.ensureIssueReadable(r.Context(), wsID, principal.UserID, *req.IssueID.value); err != nil {
				httpx.WriteError(w, err)
				return
			}
		}
		cur.IssueID = req.IssueID.value
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE planner_blocks
		SET issue_id = $1, title = $2, start_at = $3, end_at = $4, color = $5, note = $6, updated_at = NOW()
		WHERE id = $7 AND workspace_id = $8 AND user_id = $9
	`, cur.IssueID, cur.Title, cur.StartAt, cur.EndAt, cur.Color, cur.Note, blockID, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchPlannerBlock(r.Context(), wsID, principal.UserID, blockID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	uid := principal.UserID
	h.publish(r.Context(), "planner.updated", wsID, nil, &blockID, &uid)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeletePlannerBlock(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	blockID, err := httpx.ParseUUIDParam(r, "blockId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM planner_blocks WHERE id = $1 AND workspace_id = $2 AND user_id = $3
	`, blockID, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("planner block not found"))
		return
	}
	uid := principal.UserID
	h.publish(r.Context(), "planner.updated", wsID, nil, &blockID, &uid)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": blockID})
}

// --- Team Workload Aggregation ---

type MemberWorkload struct {
	UserID          uuid.UUID `json:"user_id"`
	UserName        string    `json:"user_name"`
	AvatarColor     string    `json:"avatar_color"`
	Role            string    `json:"role"`
	OpenIssues      int64     `json:"open_issues"`
	CompletedIssues int64     `json:"completed_issues"`
	OverdueIssues   int64     `json:"overdue_issues"`
	DueSoonIssues   int64     `json:"due_soon_issues"`
	TotalEstimate   int64     `json:"total_estimate"`
	LoggedMinutes   int64     `json:"logged_minutes"`
}

func (h *Handler) WorkspaceWorkload(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot view workspace workload"))
		return
	}

	var projFilter *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("project_id")); raw != "" {
		pid, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT_ID", "invalid project_id"))
			return
		}
		if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, pid, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		projFilter = &pid
	}
	fromDate, err := parseDateQuery(r.URL.Query().Get("from"), "from")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	toDate, err := parseDateQuery(r.URL.Query().Get("to"), "to")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	allowedPIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		allowedPIDs = append(allowedPIDs, pid)
	}
	if !allProjects && len(allowedPIDs) == 0 {
		httpx.WriteJSON(w, http.StatusOK, []MemberWorkload{})
		return
	}

	// Base workspace members
	mRows, err := h.db.Query(r.Context(), `
		SELECT u.id, u.name, u.avatar_color, wm.role
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1 AND u.is_active = TRUE
		ORDER BY u.name ASC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer mRows.Close()

	members := make([]MemberWorkload, 0)
	byID := make(map[uuid.UUID]int)
	for mRows.Next() {
		var m MemberWorkload
		if err := mRows.Scan(&m.UserID, &m.UserName, &m.AvatarColor, &m.Role); err != nil {
			httpx.WriteError(w, err)
			return
		}
		byID[m.UserID] = len(members)
		members = append(members, m)
	}
	if err := mRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Issue counts respecting private project access
	iRows, err := h.db.Query(r.Context(), `
		SELECT i.assignee_id,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled'))::bigint,
		       COUNT(*) FILTER (WHERE s.state_group = 'completed')::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled') AND i.due_date IS NOT NULL AND i.due_date < CURRENT_DATE)::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled') AND i.due_date IS NOT NULL AND i.due_date >= CURRENT_DATE AND i.due_date <= CURRENT_DATE + INTERVAL '7 days')::bigint,
		       COALESCE(SUM(i.estimate) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled')), 0)::bigint
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1
		  AND i.assignee_id IS NOT NULL
		  AND ($2::uuid IS NULL OR i.project_id = $2::uuid)
		  AND ($3::boolean = TRUE OR i.project_id = ANY($4::uuid[]))
		GROUP BY i.assignee_id
	`, wsID, projFilter, allProjects, allowedPIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer iRows.Close()

	for iRows.Next() {
		var uid uuid.UUID
		var openCnt, compCnt, overCnt, soonCnt, est int64
		if err := iRows.Scan(&uid, &openCnt, &compCnt, &overCnt, &soonCnt, &est); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if idx, ok := byID[uid]; ok {
			members[idx].OpenIssues = openCnt
			members[idx].CompletedIssues = compCnt
			members[idx].OverdueIssues = overCnt
			members[idx].DueSoonIssues = soonCnt
			members[idx].TotalEstimate = est
		}
	}
	if err := iRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Logged minutes respecting private project access & optional date window
	tRows, err := h.db.Query(r.Context(), `
		SELECT tl.user_id, COALESCE(SUM(tl.duration_minutes), 0)::bigint
		FROM issue_time_logs tl
		WHERE tl.workspace_id = $1
		  AND tl.user_id IS NOT NULL
		  AND ($2::uuid IS NULL OR tl.project_id = $2::uuid)
		  AND ($3::boolean = TRUE OR tl.project_id = ANY($4::uuid[]))
		  AND ($5::date IS NULL OR tl.logged_date >= $5::date)
		  AND ($6::date IS NULL OR tl.logged_date <= $6::date)
		GROUP BY tl.user_id
	`, wsID, projFilter, allProjects, allowedPIDs, fromDate, toDate)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tRows.Close()

	for tRows.Next() {
		var uid uuid.UUID
		var mins int64
		if err := tRows.Scan(&uid, &mins); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if idx, ok := byID[uid]; ok {
			members[idx].LoggedMinutes = mins
		}
	}
	if err := tRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, members)
}
