package module

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

type Handler struct {
	db            *db.Manager
	broker        *realtime.Broker
	svc           storage.Service
	signingSecret string
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	return h
}

func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

type LeadSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
}

type Module struct {
	ID              uuid.UUID    `json:"id"`
	ProjectID       uuid.UUID    `json:"project_id"`
	Name            string       `json:"name"`
	Description     string       `json:"description"`
	Status          string       `json:"status"`
	LeadID          *uuid.UUID   `json:"lead_id"`
	Lead            *LeadSummary `json:"lead"`
	StartDate       *string      `json:"start_date"`
	TargetDate      *string      `json:"target_date"`
	CreatedBy       uuid.UUID    `json:"created_by"`
	TotalIssues     int64        `json:"total_issues"`
	CompletedIssues int64        `json:"completed_issues"`
	StartedIssues   int64        `json:"started_issues"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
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
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	LeadID      *uuid.UUID `json:"lead_id"`
	StartDate   *string    `json:"start_date"`
	TargetDate  *string    `json:"target_date"`
}

type updateRequest struct {
	Name        *string        `json:"name"`
	Description *string        `json:"description"`
	Status      *string        `json:"status"`
	LeadID      optionalString `json:"lead_id"`
	StartDate   optionalString `json:"start_date"`
	TargetDate  optionalString `json:"target_date"`
}

func validStatus(s string) bool {
	switch s {
	case "planned", "in_progress", "paused", "completed", "cancelled":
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

func validateDateRange(start, target *string) error {
	if start != nil && target != nil && *target < *start {
		return httpx.BadRequest("INVALID_DATE_RANGE", "target_date must be on or after start_date")
	}
	return nil
}

func verifyLeadMember(ctx context.Context, q db.Querier, wsID uuid.UUID, leadID *uuid.UUID) error {
	if leadID == nil {
		return nil
	}
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)
	`, wsID, *leadID).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.BadRequest("INVALID_LEAD", "lead user must be a member of the workspace")
	}
	return nil
}

const moduleSelectSQL = `
	SELECT m.id, m.project_id, m.name, m.description, m.status,
	       m.lead_id, u.name, u.email, u.avatar_color,
	       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
	       TO_CHAR(m.start_date, 'YYYY-MM-DD'),
	       TO_CHAR(m.target_date, 'YYYY-MM-DD'),
	       m.created_by,
	       COUNT(mi.issue_id) AS total_issues,
	       COUNT(mi.issue_id) FILTER (WHERE s.state_group = 'completed') AS completed_issues,
	       COUNT(mi.issue_id) FILTER (WHERE s.state_group = 'started') AS started_issues,
	       m.created_at, m.updated_at
	FROM modules m
	LEFT JOIN users u ON u.id = m.lead_id
	LEFT JOIN module_issues mi ON mi.module_id = m.id
	LEFT JOIN issues i ON i.id = mi.issue_id
	LEFT JOIN states s ON s.id = i.state_id
`

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func scanModule(row pgx.Row) (Module, error) {
	return scanModuleWithAvatar(context.Background(), row, nil, "")
}

func scanModuleWithAvatar(ctx context.Context, row pgx.Row, svc storage.Service, signingSecret string) (Module, error) {
	var m Module
	var leadName, leadEmail, leadColor *string
	var avBackend, avBucket, avKey, avCT *string
	err := row.Scan(
		&m.ID, &m.ProjectID, &m.Name, &m.Description, &m.Status,
		&m.LeadID, &leadName, &leadEmail, &leadColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&m.StartDate, &m.TargetDate, &m.CreatedBy,
		&m.TotalIssues, &m.CompletedIssues, &m.StartedIssues,
		&m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		return Module{}, err
	}
	if m.LeadID != nil && leadName != nil && leadEmail != nil && leadColor != nil {
		m.Lead = &LeadSummary{
			ID:          *m.LeadID,
			Name:        *leadName,
			Email:       *leadEmail,
			AvatarColor: *leadColor,
			AvatarURL: storage.ResolveAvatarURL(
				ctx, svc, signingSecret, *m.LeadID,
				derefStr(avBackend), derefStr(avBucket), derefStr(avKey), derefStr(avCT),
			),
		}
	}
	return m, nil
}

func (h *Handler) fetchModule(ctx context.Context, projID, moduleID uuid.UUID) (Module, error) {
	row := h.db.QueryRow(ctx, moduleSelectSQL+`
		WHERE m.id = $1 AND m.project_id = $2
		GROUP BY m.id, u.id
	`, moduleID, projID)
	m, err := scanModuleWithAvatar(ctx, row, h.svc, h.signingSecret)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Module{}, httpx.NotFound("module not found")
		}
		return Module{}, err
	}
	return m, nil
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

	rows, err := h.db.Query(r.Context(), moduleSelectSQL+`
		WHERE m.project_id = $1
		GROUP BY m.id, u.id
		ORDER BY m.created_at DESC
	`, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Module, 0)
	for rows.Next() {
		m, scanErr := scanModuleWithAvatar(r.Context(), rows, h.svc, h.signingSecret)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create modules"))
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
		status = "planned"
	}
	if !validStatus(status) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be one of planned, in_progress, paused, completed, cancelled"))
		return
	}
	if err := verifyLeadMember(r.Context(), h.db, wsID, req.LeadID); err != nil {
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

	moduleID := id.New()
	_, err = h.db.Exec(r.Context(), `
		INSERT INTO modules (id, project_id, name, description, status, lead_id, start_date, target_date, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7::date, $8::date, $9)
	`, moduleID, projID, name, req.Description, status, req.LeadID, startDate, targetDate, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchModule(r.Context(), projID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "module.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &moduleID,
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
	moduleID, err := httpx.ParseUUIDParam(r, "moduleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	m, err := h.fetchModule(r.Context(), projID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m)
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
	moduleID, err := httpx.ParseUUIDParam(r, "moduleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update modules"))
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
		curStatus      string
		curLeadID      *uuid.UUID
		curStartDate   *string
		curTargetDate  *string
	)
	err = tx.QueryRow(ctx, `
		SELECT name, description, status, lead_id,
		       TO_CHAR(start_date, 'YYYY-MM-DD'),
		       TO_CHAR(target_date, 'YYYY-MM-DD')
		FROM modules
		WHERE id = $1 AND project_id = $2
		FOR UPDATE
	`, moduleID, projID).Scan(&curName, &curDescription, &curStatus, &curLeadID, &curStartDate, &curTargetDate)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("module not found"))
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
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be one of planned, in_progress, paused, completed, cancelled"))
			return
		}
		curStatus = status
	}
	if req.LeadID.set {
		if req.LeadID.value == nil || strings.TrimSpace(*req.LeadID.value) == "" {
			curLeadID = nil
		} else {
			lid, parseErr := id.Parse(strings.TrimSpace(*req.LeadID.value))
			if parseErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_LEAD", "invalid lead_id"))
				return
			}
			if err := verifyLeadMember(ctx, tx, wsID, &lid); err != nil {
				httpx.WriteError(w, err)
				return
			}
			curLeadID = &lid
		}
	}
	if req.StartDate.set {
		d, parseErr := parseDatePtr(req.StartDate.value, "start_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curStartDate = d
	}
	if req.TargetDate.set {
		d, parseErr := parseDatePtr(req.TargetDate.value, "target_date")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		curTargetDate = d
	}
	if err := validateDateRange(curStartDate, curTargetDate); err != nil {
		httpx.WriteError(w, err)
		return
	}

	_, err = tx.Exec(ctx, `
		UPDATE modules
		SET name = $1, description = $2, status = $3, lead_id = $4,
		    start_date = $5::date, target_date = $6::date, updated_at = NOW()
		WHERE id = $7 AND project_id = $8
	`, curName, curDescription, curStatus, curLeadID, curStartDate, curTargetDate, moduleID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchModule(ctx, projID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "module.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &moduleID,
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
	moduleID, err := httpx.ParseUUIDParam(r, "moduleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete modules"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM modules WHERE id = $1 AND project_id = $2
	`, moduleID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("module not found"))
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "module.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &moduleID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": moduleID})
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
	moduleID, err := httpx.ParseUUIDParam(r, "moduleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify module issues"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM modules WHERE id = $1 AND project_id = $2)
	`, moduleID, projID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("module not found"))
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
		INSERT INTO module_issues (module_id, issue_id)
		VALUES ($1, $2)
		ON CONFLICT (module_id, issue_id) DO NOTHING
	`, moduleID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchModule(r.Context(), projID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "module.issue_added",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &moduleID,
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
	moduleID, err := httpx.ParseUUIDParam(r, "moduleId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify module issues"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM modules WHERE id = $1 AND project_id = $2)
	`, moduleID, projID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("module not found"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM module_issues WHERE module_id = $1 AND issue_id = $2
	`, moduleID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchModule(r.Context(), projID, moduleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "module.issue_removed",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &moduleID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}
