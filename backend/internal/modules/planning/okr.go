package planning

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

type KeyResult struct {
	ID              uuid.UUID  `json:"id"`
	ObjectiveID     uuid.UUID  `json:"objective_id"`
	Title           string     `json:"title"`
	MetricType      string     `json:"metric_type"`
	StartValue      float64    `json:"start_value"`
	CurrentValue    float64    `json:"current_value"`
	TargetValue     float64    `json:"target_value"`
	Unit            string     `json:"unit"`
	LinkedIssueID   *uuid.UUID `json:"linked_issue_id"`
	LinkedProjectID *uuid.UUID `json:"linked_project_id"`
	OwnerID         *uuid.UUID `json:"owner_id"`
	ProgressPct     float64    `json:"progress_pct"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type Objective struct {
	ID           uuid.UUID   `json:"id"`
	WorkspaceID  uuid.UUID   `json:"workspace_id"`
	ProjectID    *uuid.UUID  `json:"project_id"`
	InitiativeID *uuid.UUID  `json:"initiative_id"`
	Title        string      `json:"title"`
	Description  string      `json:"description"`
	OwnerID      *uuid.UUID  `json:"owner_id"`
	Period       string      `json:"period"`
	Status       string      `json:"status"`
	Progress     float64     `json:"progress"`
	CreatedBy    *uuid.UUID  `json:"created_by"`
	KeyResults   []KeyResult `json:"key_results"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

func validObjectiveStatus(s string) bool {
	switch s {
	case "on_track", "at_risk", "behind", "completed", "cancelled":
		return true
	default:
		return false
	}
}

func validMetricType(s string) bool {
	switch s {
	case "number", "percentage", "currency", "boolean":
		return true
	default:
		return false
	}
}

func computeKRProgress(metricType string, startVal, currentVal, targetVal float64) float64 {
	var pct float64
	if metricType == "boolean" {
		if targetVal > startVal {
			if currentVal >= targetVal {
				pct = 100
			}
		} else if currentVal >= 1 {
			pct = 100
		}
		return pct
	}
	span := targetVal - startVal
	if span == 0 {
		if currentVal >= targetVal {
			return 100
		}
		return 0
	}
	pct = ((currentVal - startVal) / span) * 100
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return math.Round(pct*100) / 100
}

func recomputeObjectiveProgressTx(ctx context.Context, tx pgx.Tx, objID uuid.UUID) (float64, error) {
	rows, err := tx.Query(ctx, `
		SELECT metric_type, start_value, current_value, target_value
		FROM key_results
		WHERE objective_id = $1
	`, objID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var sum float64
	var count int
	for rows.Next() {
		var mt string
		var sv, cv, tv float64
		if err := rows.Scan(&mt, &sv, &cv, &tv); err != nil {
			return 0, err
		}
		sum += computeKRProgress(mt, sv, cv, tv)
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	avg := 0.0
	if count > 0 {
		avg = math.Round((sum/float64(count))*100) / 100
	}
	if _, err := tx.Exec(ctx, `
		UPDATE objectives SET progress = $1, updated_at = NOW() WHERE id = $2
	`, avg, objID); err != nil {
		return 0, err
	}
	return avg, nil
}

type createObjectiveRequest struct {
	ProjectID    *uuid.UUID `json:"project_id"`
	InitiativeID *uuid.UUID `json:"initiative_id"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	OwnerID      *uuid.UUID `json:"owner_id"`
	Period       string     `json:"period"`
	Status       string     `json:"status"`
}

type updateObjectiveRequest struct {
	ProjectID    optionalUUID `json:"project_id"`
	InitiativeID optionalUUID `json:"initiative_id"`
	Title        *string      `json:"title"`
	Description  *string      `json:"description"`
	OwnerID      optionalUUID `json:"owner_id"`
	Period       *string      `json:"period"`
	Status       *string      `json:"status"`
}

type createKeyResultRequest struct {
	Title           string     `json:"title"`
	MetricType      string     `json:"metric_type"`
	StartValue      float64    `json:"start_value"`
	CurrentValue    float64    `json:"current_value"`
	TargetValue     *float64   `json:"target_value"`
	Unit            string     `json:"unit"`
	LinkedIssueID   *uuid.UUID `json:"linked_issue_id"`
	LinkedProjectID *uuid.UUID `json:"linked_project_id"`
	OwnerID         *uuid.UUID `json:"owner_id"`
}

type updateKeyResultRequest struct {
	Title           *string      `json:"title"`
	MetricType      *string      `json:"metric_type"`
	StartValue      *float64     `json:"start_value"`
	CurrentValue    *float64     `json:"current_value"`
	TargetValue     *float64     `json:"target_value"`
	Unit            *string      `json:"unit"`
	LinkedIssueID   optionalUUID `json:"linked_issue_id"`
	LinkedProjectID optionalUUID `json:"linked_project_id"`
	OwnerID         optionalUUID `json:"owner_id"`
}

func (h *Handler) validateObjectiveRefs(ctx context.Context, wsID, userID uuid.UUID, projID, initID, ownerID *uuid.UUID, write bool) error {
	if projID != nil {
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, *projID, userID)
		if err != nil {
			return err
		}
		if write && !access.CanWrite {
			return httpx.Forbidden("FORBIDDEN", "insufficient permissions on project")
		}
	}
	if initID != nil {
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM initiatives WHERE id = $1 AND workspace_id = $2)`, *initID, wsID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.BadRequest("INVALID_INITIATIVE", "initiative_id not found in workspace")
		}
	}
	if ownerID != nil {
		var (
			ok  bool
			err error
		)
		if projID != nil {
			ok, err = h.userCanAccessProject(ctx, wsID, *projID, *ownerID)
		} else {
			ok, err = h.userInWorkspace(ctx, wsID, *ownerID)
		}
		if err != nil {
			return err
		}
		if !ok {
			if projID != nil {
				return httpx.BadRequest("INVALID_OWNER", "owner_id must be an active member with access to this project")
			}
			return httpx.BadRequest("INVALID_OWNER", "owner_id must be an active member of this workspace")
		}
	}
	return nil
}

func (h *Handler) validateKRRefs(ctx context.Context, wsID, userID uuid.UUID, objProjID, issueID, projID, ownerID *uuid.UUID) error {
	if projID != nil {
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, *projID, userID); err != nil {
			return err
		}
	}
	if issueID != nil {
		var issueProjID uuid.UUID
		err := h.db.QueryRow(ctx, `SELECT project_id FROM issues WHERE id = $1 AND workspace_id = $2`, *issueID, wsID).Scan(&issueProjID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.BadRequest("INVALID_ISSUE", "linked_issue_id not found in workspace")
			}
			return err
		}
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, issueProjID, userID); err != nil {
			return httpx.BadRequest("INVALID_ISSUE", "linked_issue_id not accessible")
		}
	}
	if ownerID != nil {
		var (
			ok  bool
			err error
		)
		if objProjID != nil {
			ok, err = h.userCanAccessProject(ctx, wsID, *objProjID, *ownerID)
		} else {
			ok, err = h.userInWorkspace(ctx, wsID, *ownerID)
		}
		if err != nil {
			return err
		}
		if !ok {
			if objProjID != nil {
				return httpx.BadRequest("INVALID_OWNER", "owner_id must be an active member with access to this project")
			}
			return httpx.BadRequest("INVALID_OWNER", "owner_id must be an active member of this workspace")
		}
	}
	return nil
}

func uuidPtrEqual(a, b *uuid.UUID) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func (h *Handler) loadKeyResults(ctx context.Context, objIDs []uuid.UUID, accessible map[uuid.UUID]struct{}, allProjects bool) (map[uuid.UUID][]KeyResult, error) {
	result := make(map[uuid.UUID][]KeyResult, len(objIDs))
	if len(objIDs) == 0 {
		return result, nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT kr.id, kr.objective_id, kr.title, kr.metric_type, kr.start_value, kr.current_value, kr.target_value,
		       kr.unit, kr.linked_issue_id, kr.linked_project_id, kr.owner_id, kr.created_at, kr.updated_at,
		       i.project_id
		FROM key_results kr
		LEFT JOIN issues i ON i.id = kr.linked_issue_id
		WHERE kr.objective_id = ANY($1)
		ORDER BY kr.created_at ASC
	`, objIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var kr KeyResult
		var linkedIssueProjID *uuid.UUID
		if err := rows.Scan(
			&kr.ID, &kr.ObjectiveID, &kr.Title, &kr.MetricType,
			&kr.StartValue, &kr.CurrentValue, &kr.TargetValue,
			&kr.Unit, &kr.LinkedIssueID, &kr.LinkedProjectID, &kr.OwnerID,
			&kr.CreatedAt, &kr.UpdatedAt, &linkedIssueProjID,
		); err != nil {
			return nil, err
		}
		// Redact links pointing into private projects the viewer cannot access.
		if !allProjects {
			if kr.LinkedProjectID != nil {
				if _, ok := accessible[*kr.LinkedProjectID]; !ok {
					kr.LinkedProjectID = nil
				}
			}
			if kr.LinkedIssueID != nil {
				if linkedIssueProjID == nil {
					kr.LinkedIssueID = nil
				} else if _, ok := accessible[*linkedIssueProjID]; !ok {
					kr.LinkedIssueID = nil
				}
			}
		}
		kr.ProgressPct = computeKRProgress(kr.MetricType, kr.StartValue, kr.CurrentValue, kr.TargetValue)
		result[kr.ObjectiveID] = append(result[kr.ObjectiveID], kr)
	}
	return result, rows.Err()
}

func (h *Handler) fetchObjective(ctx context.Context, wsID, objID, userID uuid.UUID) (Objective, error) {
	var o Objective
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, initiative_id, title, description,
		       owner_id, period, status, progress::float8, created_by, created_at, updated_at
		FROM objectives
		WHERE id = $1 AND workspace_id = $2
	`, objID, wsID).Scan(
		&o.ID, &o.WorkspaceID, &o.ProjectID, &o.InitiativeID, &o.Title, &o.Description,
		&o.OwnerID, &o.Period, &o.Status, &o.Progress, &o.CreatedBy, &o.CreatedAt, &o.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Objective{}, httpx.NotFound("objective not found")
		}
		return Objective{}, err
	}
	accessible, allProjects, _, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, userID)
	if err != nil {
		return Objective{}, err
	}
	krMap, err := h.loadKeyResults(ctx, []uuid.UUID{o.ID}, accessible, allProjects)
	if err != nil {
		return Objective{}, err
	}
	if krs := krMap[o.ID]; krs != nil {
		o.KeyResults = krs
	} else {
		o.KeyResults = make([]KeyResult, 0)
	}
	return o, nil
}

func (h *Handler) authorizeObjective(ctx context.Context, wsID, objID, userID uuid.UUID, write bool) (Objective, error) {
	o, err := h.fetchObjective(ctx, wsID, objID, userID)
	if err != nil {
		return Objective{}, err
	}
	if o.ProjectID != nil {
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, *o.ProjectID, userID)
		if err != nil {
			return Objective{}, err
		}
		if write && !access.CanWrite {
			return Objective{}, httpx.Forbidden("FORBIDDEN", "insufficient permissions on objective project")
		}
	} else {
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil {
			return Objective{}, err
		}
		if write && wsRole == auth.RoleGuest {
			return Objective{}, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify workspace objectives")
		}
	}
	return o, nil
}

func (h *Handler) ListObjectives(w http.ResponseWriter, r *http.Request) {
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

	projFilter, err := parseQueryUUID(r, "project_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if projFilter != nil {
		if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, *projFilter, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	initFilter, err := parseQueryUUID(r, "initiative_id")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	periodFilter := strings.TrimSpace(r.URL.Query().Get("period"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	if statusFilter != "" && !validObjectiveStatus(statusFilter) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid objective status filter"))
		return
	}

	accessibleIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		accessibleIDs = append(accessibleIDs, pid)
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, initiative_id, title, description,
		       owner_id, period, status, progress::float8, created_by, created_at, updated_at
		FROM objectives
		WHERE workspace_id = $1
		  AND ($2::uuid IS NULL OR project_id = $2::uuid)
		  AND ($3::uuid IS NULL OR initiative_id = $3::uuid)
		  AND ($4 = '' OR period = $4)
		  AND ($5 = '' OR status = $5)
		  AND (
		        (project_id IS NULL AND $6::bool = FALSE)
		        OR (project_id IS NOT NULL AND ($7::bool OR project_id = ANY($8::uuid[])))
		  )
		ORDER BY created_at DESC
		LIMIT 500
	`, wsID, projFilter, initFilter, periodFilter, statusFilter, wsRole == auth.RoleGuest, allProjects, accessibleIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Objective, 0)
	objIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var o Objective
		if err := rows.Scan(
			&o.ID, &o.WorkspaceID, &o.ProjectID, &o.InitiativeID, &o.Title, &o.Description,
			&o.OwnerID, &o.Period, &o.Status, &o.Progress, &o.CreatedBy, &o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if o.ProjectID != nil {
			if !allProjects {
				if _, ok := accessible[*o.ProjectID]; !ok {
					continue
				}
			}
		} else if wsRole == auth.RoleGuest {
			continue
		}
		o.KeyResults = make([]KeyResult, 0)
		items = append(items, o)
		objIDs = append(objIDs, o.ID)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	krMap, err := h.loadKeyResults(r.Context(), objIDs, accessible, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for i := range items {
		if krs := krMap[items[i].ID]; krs != nil {
			items[i].KeyResults = krs
		}
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) GetObjective(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	o, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, o)
}

func (h *Handler) CreateObjective(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create objectives"))
		return
	}

	var req createObjectiveRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 240 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 240 characters"))
		return
	}
	if len(req.Description) > 10000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
		return
	}
	period := strings.TrimSpace(req.Period)
	if len(period) > 64 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PERIOD", "period exceeds maximum length"))
		return
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "on_track"
	}
	if !validObjectiveStatus(status) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid objective status"))
		return
	}
	if err := h.validateObjectiveRefs(r.Context(), wsID, principal.UserID, req.ProjectID, req.InitiativeID, req.OwnerID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	objID := id.New()
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO objectives (id, workspace_id, project_id, initiative_id, title, description, owner_id, period, status, progress, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10)
	`, objID, wsID, req.ProjectID, req.InitiativeID, title, req.Description, req.OwnerID, period, status, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchObjective(r.Context(), wsID, objID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "objective.created", wsID, req.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateObjective(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	cur, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateObjectiveRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.ProjectID.set {
		cur.ProjectID = req.ProjectID.value
	}
	if req.InitiativeID.set {
		cur.InitiativeID = req.InitiativeID.value
	}
	if req.OwnerID.set {
		cur.OwnerID = req.OwnerID.value
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || len(title) > 240 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 240 characters"))
			return
		}
		cur.Title = title
	}
	if req.Description != nil {
		if len(*req.Description) > 10000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description exceeds maximum length"))
			return
		}
		cur.Description = *req.Description
	}
	if req.Period != nil {
		period := strings.TrimSpace(*req.Period)
		if len(period) > 64 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PERIOD", "period exceeds maximum length"))
			return
		}
		cur.Period = period
	}
	if req.Status != nil {
		status := strings.TrimSpace(*req.Status)
		if !validObjectiveStatus(status) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid objective status"))
			return
		}
		cur.Status = status
	}
	if err := h.validateObjectiveRefs(r.Context(), wsID, principal.UserID, cur.ProjectID, cur.InitiativeID, cur.OwnerID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE objectives
		SET project_id = $1, initiative_id = $2, title = $3, description = $4,
		    owner_id = $5, period = $6, status = $7, updated_at = NOW()
		WHERE id = $8 AND workspace_id = $9
	`, cur.ProjectID, cur.InitiativeID, cur.Title, cur.Description, cur.OwnerID, cur.Period, cur.Status, objID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchObjective(r.Context(), wsID, objID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "objective.updated", wsID, updated.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteObjective(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	cur, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM objectives WHERE id = $1 AND workspace_id = $2
	`, objID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(r.Context(), "objective.deleted", wsID, cur.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": objID})
}

func (h *Handler) CreateKeyResult(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	obj, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createKeyResultRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 240 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 240 characters"))
		return
	}
	metricType := strings.TrimSpace(req.MetricType)
	if metricType == "" {
		metricType = "number"
	}
	if !validMetricType(metricType) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_METRIC_TYPE", "invalid metric_type"))
		return
	}
	target := 100.0
	if metricType == "boolean" {
		target = 1.0
	}
	if req.TargetValue != nil {
		target = *req.TargetValue
	}
	unit := strings.TrimSpace(req.Unit)
	if len(unit) > 32 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UNIT", "unit exceeds maximum length"))
		return
	}
	if err := h.validateKRRefs(r.Context(), wsID, principal.UserID, obj.ProjectID, req.LinkedIssueID, req.LinkedProjectID, req.OwnerID); err != nil {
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

	krID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO key_results (id, objective_id, title, metric_type, start_value, current_value, target_value, unit, linked_issue_id, linked_project_id, owner_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, krID, objID, title, metricType, req.StartValue, req.CurrentValue, target, unit, req.LinkedIssueID, req.LinkedProjectID, req.OwnerID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := recomputeObjectiveProgressTx(ctx, tx, objID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchObjective(ctx, wsID, objID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "objective.updated", wsID, obj.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusCreated, updated)
}

func (h *Handler) UpdateKeyResult(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	krID, err := httpx.ParseUUIDParam(r, "krId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	obj, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateKeyResultRequest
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
		curTitle, curType, curUnit          string
		curStart, curCurrent, curTarget     float64
		curIssue, curProject, curOwner      *uuid.UUID
	)
	err = tx.QueryRow(ctx, `
		SELECT title, metric_type, start_value, current_value, target_value, unit,
		       linked_issue_id, linked_project_id, owner_id
		FROM key_results
		WHERE id = $1 AND objective_id = $2
		FOR UPDATE
	`, krID, objID).Scan(&curTitle, &curType, &curStart, &curCurrent, &curTarget, &curUnit, &curIssue, &curProject, &curOwner)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("key result not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || len(title) > 240 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 240 characters"))
			return
		}
		curTitle = title
	}
	if req.MetricType != nil {
		mt := strings.TrimSpace(*req.MetricType)
		if !validMetricType(mt) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_METRIC_TYPE", "invalid metric_type"))
			return
		}
		curType = mt
	}
	if req.StartValue != nil {
		curStart = *req.StartValue
	}
	if req.CurrentValue != nil {
		curCurrent = *req.CurrentValue
	}
	if req.TargetValue != nil {
		curTarget = *req.TargetValue
	}
	if req.Unit != nil {
		unit := strings.TrimSpace(*req.Unit)
		if len(unit) > 32 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_UNIT", "unit exceeds maximum length"))
			return
		}
		curUnit = unit
	}
	origIssue, origProject, origOwner := curIssue, curProject, curOwner
	if req.LinkedIssueID.set {
		curIssue = req.LinkedIssueID.value
	}
	if req.LinkedProjectID.set {
		curProject = req.LinkedProjectID.value
	}
	if req.OwnerID.set {
		curOwner = req.OwnerID.value
	}
	// Only re-validate links/owner that actually changed so a KR owner updating progress
	// (current_value) is not blocked by an unchanged private project link.
	var checkIssue, checkProject, checkOwner *uuid.UUID
	if !uuidPtrEqual(curIssue, origIssue) {
		checkIssue = curIssue
	}
	if !uuidPtrEqual(curProject, origProject) {
		checkProject = curProject
	}
	if !uuidPtrEqual(curOwner, origOwner) {
		checkOwner = curOwner
	}
	if err := h.validateKRRefs(ctx, wsID, principal.UserID, obj.ProjectID, checkIssue, checkProject, checkOwner); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(ctx, `
		UPDATE key_results
		SET title = $1, metric_type = $2, start_value = $3, current_value = $4, target_value = $5,
		    unit = $6, linked_issue_id = $7, linked_project_id = $8, owner_id = $9, updated_at = NOW()
		WHERE id = $10 AND objective_id = $11
	`, curTitle, curType, curStart, curCurrent, curTarget, curUnit, curIssue, curProject, curOwner, krID, objID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := recomputeObjectiveProgressTx(ctx, tx, objID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchObjective(ctx, wsID, objID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "objective.updated", wsID, obj.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteKeyResult(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	objID, err := httpx.ParseUUIDParam(r, "objId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	krID, err := httpx.ParseUUIDParam(r, "krId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	obj, err := h.authorizeObjective(r.Context(), wsID, objID, principal.UserID, true)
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

	tag, err := tx.Exec(ctx, `
		DELETE FROM key_results WHERE id = $1 AND objective_id = $2
	`, krID, objID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("key result not found"))
		return
	}
	if _, err := recomputeObjectiveProgressTx(ctx, tx, objID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchObjective(ctx, wsID, objID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publish(ctx, "objective.updated", wsID, obj.ProjectID, &objID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}
