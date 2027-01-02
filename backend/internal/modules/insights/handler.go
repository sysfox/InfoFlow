package insights

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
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

// RegisterRoutes mounts Phase 2 cycle burndown, velocity, and project
// insights routes. Cycle rollover is owned by cycle.Handler.Rollover so its
// archive guard and atomic CTE migration are never shadowed.
// Caller must apply authentication middleware.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/cycles/velocity", h.CycleVelocity)
	r.Get("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/burndown", h.GetCycleBurndown)
	r.Post("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/burndown", h.CaptureCycleSnapshot)
	r.Get("/workspaces/{wsId}/projects/{projId}/insights", h.ProjectInsights)
}

func (h *Handler) publish(ctx context.Context, eventType string, wsID uuid.UUID, projID, entityID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        eventType,
		WorkspaceID: wsID,
		ProjectID:   projID,
		EntityID:    entityID,
	})
}

type CycleSnapshot struct {
	ID              uuid.UUID `json:"id"`
	CycleID         uuid.UUID `json:"cycle_id"`
	SnapshotDate    string    `json:"snapshot_date"`
	TotalIssues     int       `json:"total_issues"`
	CompletedIssues int       `json:"completed_issues"`
	CancelledIssues int       `json:"cancelled_issues"`
	StartedIssues   int       `json:"started_issues"`
	TotalPoints     int       `json:"total_points"`
	CompletedPoints int       `json:"completed_points"`
	CreatedAt       time.Time `json:"created_at"`
}

type IdealPoint struct {
	Date            string  `json:"date"`
	RemainingIssues float64 `json:"remaining_issues"`
	RemainingPoints float64 `json:"remaining_points"`
}

type CycleBurndownResponse struct {
	CycleID         uuid.UUID       `json:"cycle_id"`
	CycleName       string          `json:"cycle_name"`
	Status          string          `json:"status"`
	StartDate       *string         `json:"start_date"`
	EndDate         *string         `json:"end_date"`
	CurrentTotal    int             `json:"current_total_issues"`
	CurrentDone     int             `json:"current_completed_issues"`
	CurrentCancel   int             `json:"current_cancelled_issues"`
	CurrentStarted  int             `json:"current_started_issues"`
	CurrentTotalPts int             `json:"current_total_points"`
	CurrentDonePts  int             `json:"current_completed_points"`
	Snapshots       []CycleSnapshot `json:"snapshots"`
	Ideal           []IdealPoint    `json:"ideal"`
}

func computeLiveCycleStats(ctx context.Context, q db.Querier, cycleID uuid.UUID) (total, done, cancelled, started, totalPts, donePts int, err error) {
	err = q.QueryRow(ctx, `
		SELECT COUNT(ci.issue_id)::int,
		       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'completed')::int,
		       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'cancelled')::int,
		       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'started')::int,
		       COALESCE(SUM(i.estimate), 0)::int,
		       COALESCE(SUM(i.estimate) FILTER (WHERE s.state_group = 'completed'), 0)::int
		FROM cycle_issues ci
		JOIN issues i ON i.id = ci.issue_id
		JOIN states s ON s.id = i.state_id
		WHERE ci.cycle_id = $1
	`, cycleID).Scan(&total, &done, &cancelled, &started, &totalPts, &donePts)
	return
}

func buildIdealLine(startStr, endStr *string, totalIssues, totalPoints int) []IdealPoint {
	if startStr == nil || endStr == nil {
		return []IdealPoint{}
	}
	start, err1 := time.Parse("2006-01-02", *startStr)
	end, err2 := time.Parse("2006-01-02", *endStr)
	if err1 != nil || err2 != nil || end.Before(start) {
		return []IdealPoint{}
	}
	days := int(end.Sub(start).Hours() / 24)
	if days > 180 {
		days = 180
	}
	points := make([]IdealPoint, 0, days+1)
	if days == 0 {
		points = append(points, IdealPoint{
			Date:            start.Format("2006-01-02"),
			RemainingIssues: float64(totalIssues),
			RemainingPoints: float64(totalPoints),
		})
		return points
	}
	for d := 0; d <= days; d++ {
		frac := 1.0 - float64(d)/float64(days)
		points = append(points, IdealPoint{
			Date:            start.AddDate(0, 0, d).Format("2006-01-02"),
			RemainingIssues: math.Round(float64(totalIssues)*frac*100) / 100,
			RemainingPoints: math.Round(float64(totalPoints)*frac*100) / 100,
		})
	}
	return points
}

func (h *Handler) GetCycleBurndown(w http.ResponseWriter, r *http.Request) {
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

	var resp CycleBurndownResponse
	resp.CycleID = cycleID
	err = h.db.QueryRow(r.Context(), `
		SELECT name, status, TO_CHAR(start_date, 'YYYY-MM-DD'), TO_CHAR(end_date, 'YYYY-MM-DD')
		FROM cycles
		WHERE id = $1 AND project_id = $2
	`, cycleID, projID).Scan(&resp.CycleName, &resp.Status, &resp.StartDate, &resp.EndDate)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("cycle not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	resp.CurrentTotal, resp.CurrentDone, resp.CurrentCancel, resp.CurrentStarted, resp.CurrentTotalPts, resp.CurrentDonePts, err =
		computeLiveCycleStats(r.Context(), h.db, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, cycle_id, TO_CHAR(snapshot_date, 'YYYY-MM-DD'),
		       total_issues, completed_issues, cancelled_issues, started_issues,
		       total_points, completed_points, created_at
		FROM cycle_snapshots
		WHERE cycle_id = $1
		ORDER BY snapshot_date ASC
	`, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	resp.Snapshots = make([]CycleSnapshot, 0)
	for rows.Next() {
		var s CycleSnapshot
		if err := rows.Scan(
			&s.ID, &s.CycleID, &s.SnapshotDate,
			&s.TotalIssues, &s.CompletedIssues, &s.CancelledIssues, &s.StartedIssues,
			&s.TotalPoints, &s.CompletedPoints, &s.CreatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		resp.Snapshots = append(resp.Snapshots, s)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	resp.Ideal = buildIdealLine(resp.StartDate, resp.EndDate, resp.CurrentTotal, resp.CurrentTotalPts)
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type captureSnapshotRequest struct {
	SnapshotDate string `json:"snapshot_date"`
}

func (h *Handler) CaptureCycleSnapshot(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to capture cycle snapshot"))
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

	snapDate := time.Now().UTC().Format("2006-01-02")
	if r.ContentLength > 0 {
		var req captureSnapshotRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if d := strings.TrimSpace(req.SnapshotDate); d != "" {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "snapshot_date must be in YYYY-MM-DD format"))
				return
			}
			snapDate = d
		}
	}

	total, done, cancelled, started, totalPts, donePts, err := computeLiveCycleStats(r.Context(), h.db, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var snap CycleSnapshot
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO cycle_snapshots (
			id, cycle_id, snapshot_date, total_issues, completed_issues,
			cancelled_issues, started_issues, total_points, completed_points
		) VALUES ($1, $2, $3::date, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (cycle_id, snapshot_date) DO UPDATE SET
			total_issues = EXCLUDED.total_issues,
			completed_issues = EXCLUDED.completed_issues,
			cancelled_issues = EXCLUDED.cancelled_issues,
			started_issues = EXCLUDED.started_issues,
			total_points = EXCLUDED.total_points,
			completed_points = EXCLUDED.completed_points
		RETURNING id, cycle_id, TO_CHAR(snapshot_date, 'YYYY-MM-DD'),
		          total_issues, completed_issues, cancelled_issues, started_issues,
		          total_points, completed_points, created_at
	`, id.New(), cycleID, snapDate, total, done, cancelled, started, totalPts, donePts).Scan(
		&snap.ID, &snap.CycleID, &snap.SnapshotDate,
		&snap.TotalIssues, &snap.CompletedIssues, &snap.CancelledIssues, &snap.StartedIssues,
		&snap.TotalPoints, &snap.CompletedPoints, &snap.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publish(r.Context(), "cycle.updated", wsID, &projID, &cycleID)
	httpx.WriteJSON(w, http.StatusOK, snap)
}

type CycleVelocityEntry struct {
	CycleID         uuid.UUID `json:"cycle_id"`
	Name            string    `json:"name"`
	Status          string    `json:"status"`
	StartDate       *string   `json:"start_date"`
	EndDate         *string   `json:"end_date"`
	TotalIssues     int64     `json:"total_issues"`
	CompletedIssues int64     `json:"completed_issues"`
	CancelledIssues int64     `json:"cancelled_issues"`
	TotalPoints     int64     `json:"total_points"`
	CompletedPoints int64     `json:"completed_points"`
}

type CycleVelocityResponse struct {
	Cycles             []CycleVelocityEntry `json:"cycles"`
	AvgCompletedIssues float64              `json:"avg_completed_issues"`
	AvgCompletedPoints float64              `json:"avg_completed_points"`
}

func (h *Handler) CycleVelocity(w http.ResponseWriter, r *http.Request) {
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
		SELECT c.id, c.name, c.status,
		       TO_CHAR(c.start_date, 'YYYY-MM-DD'),
		       TO_CHAR(c.end_date, 'YYYY-MM-DD'),
		       COUNT(ci.issue_id)::bigint,
		       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'completed')::bigint,
		       COUNT(ci.issue_id) FILTER (WHERE s.state_group = 'cancelled')::bigint,
		       COALESCE(SUM(i.estimate), 0)::bigint,
		       COALESCE(SUM(i.estimate) FILTER (WHERE s.state_group = 'completed'), 0)::bigint
		FROM cycles c
		LEFT JOIN cycle_issues ci ON ci.cycle_id = c.id
		LEFT JOIN issues i ON i.id = ci.issue_id
		LEFT JOIN states s ON s.id = i.state_id
		WHERE c.project_id = $1 AND c.status IN ('completed', 'active')
		GROUP BY c.id
		ORDER BY c.start_date ASC NULLS LAST, c.created_at ASC
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	resp := CycleVelocityResponse{Cycles: make([]CycleVelocityEntry, 0)}
	var compCycles int64
	var sumIssues, sumPoints int64
	for rows.Next() {
		var e CycleVelocityEntry
		if err := rows.Scan(
			&e.CycleID, &e.Name, &e.Status, &e.StartDate, &e.EndDate,
			&e.TotalIssues, &e.CompletedIssues, &e.CancelledIssues,
			&e.TotalPoints, &e.CompletedPoints,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if e.Status == "completed" {
			compCycles++
			sumIssues += e.CompletedIssues
			sumPoints += e.CompletedPoints
		}
		resp.Cycles = append(resp.Cycles, e)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if compCycles > 0 {
		resp.AvgCompletedIssues = math.Round((float64(sumIssues)/float64(compCycles))*100) / 100
		resp.AvgCompletedPoints = math.Round((float64(sumPoints)/float64(compCycles))*100) / 100
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type rolloverRequest struct {
	TargetCycleID string `json:"target_cycle_id"`
	MarkCompleted bool   `json:"mark_completed"`
}

type RolloverResponse struct {
	SourceCycleID uuid.UUID   `json:"source_cycle_id"`
	TargetCycleID uuid.UUID   `json:"target_cycle_id"`
	MovedCount    int         `json:"moved_count"`
	IssueIDs      []uuid.UUID `json:"issue_ids"`
	MarkedDone    bool        `json:"marked_completed"`
}

func (h *Handler) RolloverCycle(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to roll over cycles"))
		return
	}

	var req rolloverRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetID, err := uuid.Parse(strings.TrimSpace(req.TargetCycleID))
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_CYCLE", "invalid target_cycle_id"))
		return
	}
	if targetID == cycleID {
		httpx.WriteError(w, httpx.BadRequest("SAME_CYCLE", "target_cycle_id must differ from source cycle"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var srcExists, tgtExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)`, cycleID, projID).Scan(&srcExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !srcExists {
		httpx.WriteError(w, httpx.NotFound("source cycle not found"))
		return
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)`, targetID, projID).Scan(&tgtExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !tgtExists {
		httpx.WriteError(w, httpx.NotFound("target cycle not found in project"))
		return
	}

	// Capture source stats before moving unfinished issues
	total, done, cancelled, started, totalPts, donePts, err := computeLiveCycleStats(ctx, tx, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := tx.Query(ctx, `
		SELECT ci.issue_id
		FROM cycle_issues ci
		JOIN issues i ON i.id = ci.issue_id
		JOIN states s ON s.id = i.state_id
		WHERE ci.cycle_id = $1
		  AND s.state_group NOT IN ('completed', 'cancelled')
	`, cycleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var iid uuid.UUID
		if err := rows.Scan(&iid); err != nil {
			rows.Close()
			httpx.WriteError(w, err)
			return
		}
		issueIDs = append(issueIDs, iid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		httpx.WriteError(w, err)
		return
	}
	rows.Close()

	if len(issueIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO cycle_issues (cycle_id, issue_id)
			SELECT $1, unnest($2::uuid[])
			ON CONFLICT (cycle_id, issue_id) DO NOTHING
		`, targetID, issueIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM cycle_issues
			WHERE cycle_id = $1 AND issue_id = ANY($2::uuid[])
		`, cycleID, issueIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if req.MarkCompleted {
		snapJSON, _ := json.Marshal(map[string]any{
			"total_issues":     total,
			"completed_issues": done,
			"cancelled_issues": cancelled,
			"started_issues":   started,
			"total_points":     totalPts,
			"completed_points": donePts,
			"rolled_over":      len(issueIDs),
			"target_cycle_id":  targetID,
			"completed_at":     time.Now().UTC().Format(time.RFC3339),
		})
		if _, err := tx.Exec(ctx, `
			UPDATE cycles
			SET status = 'completed', completed_snapshot = $1::jsonb, updated_at = NOW()
			WHERE id = $2 AND project_id = $3
		`, string(snapJSON), cycleID, projID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publish(ctx, "cycle.updated", wsID, &projID, &cycleID)
	h.publish(ctx, "cycle.updated", wsID, &projID, &targetID)
	httpx.WriteJSON(w, http.StatusOK, RolloverResponse{
		SourceCycleID: cycleID,
		TargetCycleID: targetID,
		MovedCount:    len(issueIDs),
		IssueIDs:      issueIDs,
		MarkedDone:    req.MarkCompleted,
	})
}

// --- Project Insights ---

type DistributionItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

type CFDPoint struct {
	Date      string `json:"date"`
	Backlog   int64  `json:"backlog"`
	Unstarted int64  `json:"unstarted"`
	Started   int64  `json:"started"`
	Completed int64  `json:"completed"`
	Cancelled int64  `json:"cancelled"`
}

type ProjectInsightsResponse struct {
	ProjectID            uuid.UUID          `json:"project_id"`
	TotalIssues          int64              `json:"total_issues"`
	OpenIssues           int64              `json:"open_issues"`
	CompletedIssues      int64              `json:"completed_issues"`
	OverdueCount         int64              `json:"overdue_count"`
	BlockedCount         int64              `json:"blocked_count"`
	AvgLeadTimeHours     float64            `json:"avg_lead_time_hours"`
	AvgCycleTimeHours    float64            `json:"avg_cycle_time_hours"`
	StateDistribution    []DistributionItem `json:"state_distribution"`
	PriorityDistribution []DistributionItem `json:"priority_distribution"`
	CFD                  []CFDPoint         `json:"cfd"`
}

func stateGroupLabel(group string) string {
	switch group {
	case "backlog":
		return "Backlog"
	case "unstarted":
		return "Todo"
	case "started":
		return "In Progress"
	case "completed":
		return "Done"
	case "cancelled":
		return "Cancelled"
	default:
		return group
	}
}

func (h *Handler) ProjectInsights(w http.ResponseWriter, r *http.Request) {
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

	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n < 7 {
				n = 7
			}
			if n > 90 {
				n = 90
			}
			days = n
		}
	}

	ctx := r.Context()
	resp := ProjectInsightsResponse{
		ProjectID:            projID,
		StateDistribution:    make([]DistributionItem, 0),
		PriorityDistribution: make([]DistributionItem, 0),
		CFD:                  make([]CFDPoint, 0),
	}

	// Summary metrics
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled'))::bigint,
		       COUNT(*) FILTER (WHERE s.state_group = 'completed')::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled') AND i.due_date IS NOT NULL AND i.due_date < CURRENT_DATE)::bigint,
		       COALESCE(AVG(EXTRACT(EPOCH FROM (i.updated_at - i.created_at)) / 3600.0) FILTER (WHERE s.state_group = 'completed'), 0)::float8
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
	`, wsID, projID).Scan(
		&resp.TotalIssues, &resp.OpenIssues, &resp.CompletedIssues, &resp.OverdueCount, &resp.AvgLeadTimeHours,
	); err != nil {
		httpx.WriteError(w, err)
		return
	}
	resp.AvgLeadTimeHours = math.Round(resp.AvgLeadTimeHours*100) / 100

	// Avg cycle time: from earliest state_id change activity (if recorded) to updated_at for completed issues, else lead time.
	if err := h.db.QueryRow(ctx, `
		WITH first_move AS (
			SELECT ia.issue_id, MIN(ia.created_at) AS started_at
			FROM issue_activities ia
			JOIN issues i ON i.id = ia.issue_id
			WHERE i.project_id = $2 AND ia.field = 'state_id'
			GROUP BY ia.issue_id
		)
		SELECT COALESCE(AVG(GREATEST(0, EXTRACT(EPOCH FROM (i.updated_at - COALESCE(fm.started_at, i.created_at))) / 3600.0)), 0)::float8
		FROM issues i
		JOIN states s ON s.id = i.state_id
		LEFT JOIN first_move fm ON fm.issue_id = i.id
		WHERE i.workspace_id = $1 AND i.project_id = $2 AND s.state_group = 'completed'
	`, wsID, projID).Scan(&resp.AvgCycleTimeHours); err != nil {
		httpx.WriteError(w, err)
		return
	}
	resp.AvgCycleTimeHours = math.Round(resp.AvgCycleTimeHours*100) / 100

	// Blocked open issues using issue_relations
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(DISTINCT i.id)::bigint
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
		  AND s.state_group NOT IN ('completed', 'cancelled')
		  AND (
			EXISTS (SELECT 1 FROM issue_relations r WHERE r.source_issue_id = i.id AND r.relation_type = 'blocked_by')
			OR EXISTS (SELECT 1 FROM issue_relations r WHERE r.target_issue_id = i.id AND r.relation_type = 'blocks')
		  )
	`, wsID, projID).Scan(&resp.BlockedCount); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// State distribution
	sRows, err := h.db.Query(ctx, `
		SELECT s.state_group, COUNT(i.id)::bigint
		FROM states s
		LEFT JOIN issues i ON i.state_id = s.id AND i.project_id = $1
		WHERE s.project_id = $1
		GROUP BY s.state_group
		ORDER BY CASE s.state_group
			WHEN 'backlog' THEN 1
			WHEN 'unstarted' THEN 2
			WHEN 'started' THEN 3
			WHEN 'completed' THEN 4
			WHEN 'cancelled' THEN 5
			ELSE 6
		END
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer sRows.Close()
	for sRows.Next() {
		var d DistributionItem
		if err := sRows.Scan(&d.Key, &d.Count); err != nil {
			httpx.WriteError(w, err)
			return
		}
		d.Label = stateGroupLabel(d.Key)
		resp.StateDistribution = append(resp.StateDistribution, d)
	}
	if err := sRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Priority distribution
	pRows, err := h.db.Query(ctx, `
		SELECT i.priority, COUNT(*)::bigint
		FROM issues i
		WHERE i.workspace_id = $1 AND i.project_id = $2
		GROUP BY i.priority
		ORDER BY CASE i.priority
			WHEN 'urgent' THEN 1
			WHEN 'high' THEN 2
			WHEN 'medium' THEN 3
			WHEN 'low' THEN 4
			ELSE 5
		END
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer pRows.Close()
	for pRows.Next() {
		var d DistributionItem
		if err := pRows.Scan(&d.Key, &d.Count); err != nil {
			httpx.WriteError(w, err)
			return
		}
		d.Label = d.Key
		resp.PriorityDistribution = append(resp.PriorityDistribution, d)
	}
	if err := pRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Cumulative flow diagram over trailing N days (cohort based on issue created_at)
	cRows, err := h.db.Query(ctx, `
		WITH days AS (
			SELECT generate_series(CURRENT_DATE - ($3::int - 1), CURRENT_DATE, INTERVAL '1 day')::date AS d
		)
		SELECT TO_CHAR(days.d, 'YYYY-MM-DD'),
		       COUNT(i.id) FILTER (WHERE s.state_group = 'backlog')::bigint,
		       COUNT(i.id) FILTER (WHERE s.state_group = 'unstarted')::bigint,
		       COUNT(i.id) FILTER (WHERE s.state_group = 'started')::bigint,
		       COUNT(i.id) FILTER (WHERE s.state_group = 'completed')::bigint,
		       COUNT(i.id) FILTER (WHERE s.state_group = 'cancelled')::bigint
		FROM days
		LEFT JOIN issues i ON i.workspace_id = $1 AND i.project_id = $2 AND i.created_at::date <= days.d
		LEFT JOIN states s ON s.id = i.state_id
		GROUP BY days.d
		ORDER BY days.d ASC
	`, wsID, projID, days)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer cRows.Close()
	for cRows.Next() {
		var pt CFDPoint
		if err := cRows.Scan(&pt.Date, &pt.Backlog, &pt.Unstarted, &pt.Started, &pt.Completed, &pt.Cancelled); err != nil {
			httpx.WriteError(w, err)
			return
		}
		resp.CFD = append(resp.CFD, pt)
	}
	if err := cRows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, resp)
}
