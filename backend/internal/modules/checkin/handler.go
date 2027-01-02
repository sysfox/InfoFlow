package checkin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const (
	maxTitleLen         = 200
	maxPromptLen        = 2000
	maxCronLen          = 100
	maxParticipants     = 500
	maxResponseBody     = 10000
	maxCheckinsListCap  = 500
	dateLayout          = "2006-01-02"
)

var validMoods = map[string]bool{
	"":         true,
	"great":    true,
	"good":     true,
	"okay":     true,
	"blocked":  true,
	"stressed": true,
}

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/checkins", h.List)
	r.Post("/workspaces/{wsId}/checkins", h.Create)
	r.Get("/workspaces/{wsId}/checkins/{checkinId}", h.Get)
	r.Patch("/workspaces/{wsId}/checkins/{checkinId}", h.Update)
	r.Delete("/workspaces/{wsId}/checkins/{checkinId}", h.Delete)

	r.Get("/workspaces/{wsId}/checkins/{checkinId}/responses", h.ListResponses)
	r.Post("/workspaces/{wsId}/checkins/{checkinId}/responses", h.UpsertResponse)
	r.Put("/workspaces/{wsId}/checkins/{checkinId}/responses", h.UpsertResponse)
	r.Delete("/workspaces/{wsId}/checkins/{checkinId}/responses/{responseId}", h.DeleteResponse)
}

type checkinAccess struct {
	wsRole     string
	canRead    bool
	canWrite   bool
	canAdmin   bool
	isArchived bool
}

func computeProjectCheckinAccess(wsRole string, pa auth.ProjectAccess, isCreator bool) checkinAccess {
	isManager := auth.IsWorkspaceManager(wsRole)
	return checkinAccess{
		wsRole:     wsRole,
		canRead:    pa.CanRead,
		canWrite:   pa.CanWrite,
		canAdmin:   isManager || pa.CanAdmin || (pa.CanWrite && isCreator),
		isArchived: pa.IsArchived,
	}
}

func computeWorkspaceCheckinAccess(wsRole string, isCreator bool) (checkinAccess, bool) {
	if wsRole == auth.RoleGuest {
		return checkinAccess{}, false
	}
	isManager := auth.IsWorkspaceManager(wsRole)
	return checkinAccess{
		wsRole:   wsRole,
		canRead:  true,
		canWrite: true,
		canAdmin: isManager || isCreator,
	}, true
}

func (h *Handler) fetchCheckinAndAccess(ctx context.Context, wsID, checkinID, userID uuid.UUID) (Checkin, checkinAccess, error) {
	var ci Checkin
	err := h.db.QueryRow(ctx, `
		SELECT c.id, c.workspace_id, c.project_id, c.title, c.prompt, c.schedule_cron,
		       c.participant_ids, c.is_enabled, c.created_by,
		       (SELECT COUNT(*) FROM checkin_responses r WHERE r.checkin_id = c.id),
		       c.created_at, c.updated_at
		FROM checkins c
		WHERE c.id = $1 AND c.workspace_id = $2
	`, checkinID, wsID).Scan(
		&ci.ID, &ci.WorkspaceID, &ci.ProjectID, &ci.Title, &ci.Prompt, &ci.ScheduleCron,
		&ci.ParticipantIDs, &ci.IsEnabled, &ci.CreatedBy, &ci.ResponseCount,
		&ci.CreatedAt, &ci.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Checkin{}, checkinAccess{}, httpx.NotFound("check-in not found")
		}
		return Checkin{}, checkinAccess{}, err
	}
	if ci.ParticipantIDs == nil {
		ci.ParticipantIDs = []uuid.UUID{}
	}

	wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
	if err != nil {
		return Checkin{}, checkinAccess{}, err
	}
	isCreator := ci.CreatedBy != nil && *ci.CreatedBy == userID

	if ci.ProjectID != nil {
		pa, err := auth.GetProjectAccess(ctx, h.db, wsID, *ci.ProjectID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return Checkin{}, checkinAccess{}, httpx.NotFound("check-in not found")
			}
			return Checkin{}, checkinAccess{}, err
		}
		return ci, computeProjectCheckinAccess(wsRole, pa, isCreator), nil
	}
	acc, ok := computeWorkspaceCheckinAccess(wsRole, isCreator)
	if !ok {
		return Checkin{}, checkinAccess{}, httpx.NotFound("check-in not found")
	}
	return ci, acc, nil
}

func (h *Handler) validateParticipants(ctx context.Context, wsID uuid.UUID, raw []uuid.UUID) ([]uuid.UUID, error) {
	if len(raw) == 0 {
		return []uuid.UUID{}, nil
	}
	if len(raw) > maxParticipants {
		return nil, httpx.BadRequest("TOO_MANY_PARTICIPANTS", "too many participants")
	}
	seen := make(map[uuid.UUID]struct{}, len(raw))
	dedup := make([]uuid.UUID, 0, len(raw))
	for _, uid := range raw {
		if uid == uuid.Nil {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		dedup = append(dedup, uid)
	}
	if len(dedup) == 0 {
		return []uuid.UUID{}, nil
	}
	var count int
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM workspace_members WHERE workspace_id = $1 AND user_id = ANY($2)
	`, wsID, dedup).Scan(&count); err != nil {
		return nil, err
	}
	if count != len(dedup) {
		return nil, httpx.BadRequest("INVALID_PARTICIPANT", "all participants must be workspace members")
	}
	return dedup, nil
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
	accessible, allProjects, _, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var projFilter *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("project_id")); raw != "" {
		pid, pErr := id.Parse(raw)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT_ID", "invalid project_id"))
			return
		}
		if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, pid, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		projFilter = &pid
	}

	limit, offset := httpx.ParsePagination(r, maxCheckinsListCap, maxCheckinsListCap)
	guestOnlyProjects := wsRole == auth.RoleGuest
	accessibleIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		accessibleIDs = append(accessibleIDs, pid)
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT c.id, c.workspace_id, c.project_id, c.title, c.prompt, c.schedule_cron,
		       c.participant_ids, c.is_enabled, c.created_by,
		       (SELECT COUNT(*) FROM checkin_responses r WHERE r.checkin_id = c.id),
		       c.created_at, c.updated_at
		FROM checkins c
		WHERE c.workspace_id = $1
		  AND ($2::uuid IS NULL OR c.project_id = $2)
		  AND ($3::bool = FALSE OR c.project_id IS NOT NULL)
		  AND ($4::bool OR c.project_id IS NULL OR c.project_id = ANY($5::uuid[]))
		ORDER BY c.is_enabled DESC, c.created_at DESC
		LIMIT $6 OFFSET $7
	`, wsID, projFilter, guestOnlyProjects, allProjects, accessibleIDs, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Checkin, 0)
	for rows.Next() {
		var ci Checkin
		if scanErr := rows.Scan(
			&ci.ID, &ci.WorkspaceID, &ci.ProjectID, &ci.Title, &ci.Prompt, &ci.ScheduleCron,
			&ci.ParticipantIDs, &ci.IsEnabled, &ci.CreatedBy, &ci.ResponseCount,
			&ci.CreatedAt, &ci.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if ci.ParticipantIDs == nil {
			ci.ParticipantIDs = []uuid.UUID{}
		}
		items = append(items, ci)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createCheckinRequest struct {
	ProjectID      *uuid.UUID  `json:"project_id"`
	Title          string      `json:"title"`
	Prompt         string      `json:"prompt"`
	ScheduleCron   string      `json:"schedule_cron"`
	ParticipantIDs []uuid.UUID `json:"participant_ids"`
	IsEnabled      *bool       `json:"is_enabled"`
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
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

	var req createCheckinRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.ProjectID != nil {
		pa, err := auth.GetProjectAccess(r.Context(), h.db, wsID, *req.ProjectID, principal.UserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if err := auth.RequireProjectWritable(pa); err != nil {
			httpx.WriteError(w, err)
			return
		}
	} else if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot create check-ins"))
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 200 characters"))
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" || utf8.RuneCountInString(prompt) > maxPromptLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PROMPT", "prompt must be between 1 and 2000 characters"))
		return
	}
	cron := strings.TrimSpace(req.ScheduleCron)
	if len(cron) > maxCronLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_SCHEDULE", "schedule_cron is too long"))
		return
	}
	participants, err := h.validateParticipants(r.Context(), wsID, req.ParticipantIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	isEnabled := true
	if req.IsEnabled != nil {
		isEnabled = *req.IsEnabled
	}

	ciID := id.New()
	var ci Checkin
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO checkins (id, workspace_id, project_id, title, prompt, schedule_cron, participant_ids, is_enabled, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, workspace_id, project_id, title, prompt, schedule_cron, participant_ids, is_enabled, created_by, created_at, updated_at
	`, ciID, wsID, req.ProjectID, title, prompt, cron, participants, isEnabled, principal.UserID).Scan(
		&ci.ID, &ci.WorkspaceID, &ci.ProjectID, &ci.Title, &ci.Prompt, &ci.ScheduleCron,
		&ci.ParticipantIDs, &ci.IsEnabled, &ci.CreatedBy, &ci.CreatedAt, &ci.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if ci.ParticipantIDs == nil {
		ci.ParticipantIDs = []uuid.UUID{}
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "checkin.created",
		WorkspaceID: wsID,
		ProjectID:   ci.ProjectID,
		EntityID:    &ci.ID,
	})
	httpx.WriteJSON(w, http.StatusCreated, ci)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ci, _, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, ci)
}

type updateCheckinRequest struct {
	Title          *string     `json:"title"`
	Prompt         *string     `json:"prompt"`
	ScheduleCron   *string     `json:"schedule_cron"`
	ParticipantIDs []uuid.UUID `json:"participant_ids"`
	IsEnabled      *bool       `json:"is_enabled"`
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ci, acc, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update check-in"))
		return
	}

	var req updateCheckinRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || utf8.RuneCountInString(title) > maxTitleLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 200 characters"))
			return
		}
		ci.Title = title
	}
	if req.Prompt != nil {
		prompt := strings.TrimSpace(*req.Prompt)
		if prompt == "" || utf8.RuneCountInString(prompt) > maxPromptLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROMPT", "prompt must be between 1 and 2000 characters"))
			return
		}
		ci.Prompt = prompt
	}
	if req.ScheduleCron != nil {
		cron := strings.TrimSpace(*req.ScheduleCron)
		if len(cron) > maxCronLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SCHEDULE", "schedule_cron is too long"))
			return
		}
		ci.ScheduleCron = cron
	}
	if req.ParticipantIDs != nil {
		participants, vErr := h.validateParticipants(r.Context(), wsID, req.ParticipantIDs)
		if vErr != nil {
			httpx.WriteError(w, vErr)
			return
		}
		ci.ParticipantIDs = participants
	}
	if req.IsEnabled != nil {
		ci.IsEnabled = *req.IsEnabled
	}

	err = h.db.QueryRow(r.Context(), `
		UPDATE checkins
		SET title = $1, prompt = $2, schedule_cron = $3, participant_ids = $4, is_enabled = $5, updated_at = NOW()
		WHERE id = $6 AND workspace_id = $7
		RETURNING updated_at
	`, ci.Title, ci.Prompt, ci.ScheduleCron, ci.ParticipantIDs, ci.IsEnabled, checkinID, wsID).Scan(&ci.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "checkin.updated",
		WorkspaceID: wsID,
		ProjectID:   ci.ProjectID,
		EntityID:    &ci.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, ci)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ci, acc, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete check-in"))
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM checkins WHERE id = $1 AND workspace_id = $2`, checkinID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "checkin.deleted",
		WorkspaceID: wsID,
		ProjectID:   ci.ProjectID,
		EntityID:    &ci.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": checkinID})
}

func parseOptionalDate(raw string) (*string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if _, err := time.Parse(dateLayout, s); err != nil {
		return nil, httpx.BadRequest("INVALID_DATE", "date must be in YYYY-MM-DD format")
	}
	return &s, nil
}

func (h *Handler) ListResponses(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, _, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	q := r.URL.Query()
	dateFrom, err := parseOptionalDate(q.Get("date_from"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	dateTo, err := parseOptionalDate(q.Get("date_to"))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var userFilter *uuid.UUID
	if raw := strings.TrimSpace(q.Get("user_id")); raw != "" {
		uid, pErr := id.Parse(raw)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_USER_ID", "invalid user_id"))
			return
		}
		userFilter = &uid
	}
	limit, offset := httpx.ParsePagination(r, 100, 500)

	rows, err := h.db.Query(r.Context(), `
		SELECT r.id, r.checkin_id, r.user_id, TO_CHAR(r.response_date, 'YYYY-MM-DD'),
		       r.body, r.mood, r.created_at, r.updated_at,
		       u.id, u.name, u.email, u.avatar_color
		FROM checkin_responses r
		LEFT JOIN users u ON u.id = r.user_id
		WHERE r.checkin_id = $1
		  AND ($2::date IS NULL OR r.response_date >= $2::date)
		  AND ($3::date IS NULL OR r.response_date <= $3::date)
		  AND ($4::uuid IS NULL OR r.user_id = $4)
		ORDER BY r.response_date DESC, r.updated_at DESC
		LIMIT $5 OFFSET $6
	`, checkinID, dateFrom, dateTo, userFilter, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	groups := make([]DateGroup, 0)
	indexByDate := make(map[string]int)
	for rows.Next() {
		var (
			resp                   Response
			uID                    *uuid.UUID
			uName, uEmail, uAvatar *string
		)
		if scanErr := rows.Scan(
			&resp.ID, &resp.CheckinID, &resp.UserID, &resp.ResponseDate,
			&resp.Body, &resp.Mood, &resp.CreatedAt, &resp.UpdatedAt,
			&uID, &uName, &uEmail, &uAvatar,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if uID != nil && uName != nil && uEmail != nil && uAvatar != nil {
			resp.Author = &AuthorSummary{ID: *uID, Name: *uName, Email: *uEmail, AvatarColor: *uAvatar}
		}
		idx, ok := indexByDate[resp.ResponseDate]
		if !ok {
			idx = len(groups)
			indexByDate[resp.ResponseDate] = idx
			groups = append(groups, DateGroup{
				ResponseDate: resp.ResponseDate,
				Responses:    []Response{},
			})
		}
		groups[idx].Responses = append(groups[idx].Responses, resp)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"checkin_id": checkinID,
		"groups":     groups,
	})
}

type upsertResponseRequest struct {
	ResponseDate string `json:"response_date"`
	Body         string `json:"body"`
	Mood         string `json:"mood"`
}

func (h *Handler) UpsertResponse(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ci, acc, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to submit check-in responses"))
		return
	}
	if acc.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}
	if !ci.IsEnabled {
		httpx.WriteError(w, httpx.BadRequest("CHECKIN_DISABLED", "this check-in is disabled"))
		return
	}

	var req upsertResponseRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	respDate := strings.TrimSpace(req.ResponseDate)
	if respDate == "" {
		respDate = time.Now().UTC().Format(dateLayout)
	} else if _, err := time.Parse(dateLayout, respDate); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "response_date must be in YYYY-MM-DD format"))
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" || utf8.RuneCountInString(body) > maxResponseBody {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 10000 characters"))
		return
	}
	mood := strings.TrimSpace(req.Mood)
	if !validMoods[mood] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_MOOD", "mood must be one of '', great, good, okay, blocked, stressed"))
		return
	}

	respID := id.New()
	var resp Response
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO checkin_responses (id, checkin_id, user_id, response_date, body, mood)
		VALUES ($1, $2, $3, $4::date, $5, $6)
		ON CONFLICT (checkin_id, user_id, response_date)
		DO UPDATE SET body = EXCLUDED.body, mood = EXCLUDED.mood, updated_at = NOW()
		RETURNING id, checkin_id, user_id, TO_CHAR(response_date, 'YYYY-MM-DD'), body, mood, created_at, updated_at
	`, respID, checkinID, principal.UserID, respDate, body, mood).Scan(
		&resp.ID, &resp.CheckinID, &resp.UserID, &resp.ResponseDate,
		&resp.Body, &resp.Mood, &resp.CreatedAt, &resp.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "checkin.response_upserted",
		WorkspaceID: wsID,
		ProjectID:   ci.ProjectID,
		EntityID:    &checkinID,
	})
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) DeleteResponse(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	checkinID, err := httpx.ParseUUIDParam(r, "checkinId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	responseID, err := httpx.ParseUUIDParam(r, "responseId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ci, acc, err := h.fetchCheckinAndAccess(r.Context(), wsID, checkinID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete check-in responses"))
		return
	}
	if acc.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	var ownerID uuid.UUID
	err = h.db.QueryRow(r.Context(), `
		SELECT user_id FROM checkin_responses WHERE id = $1 AND checkin_id = $2
	`, responseID, checkinID).Scan(&ownerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("check-in response not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if ownerID != principal.UserID && !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or check-in admin can delete this response"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `DELETE FROM checkin_responses WHERE id = $1 AND checkin_id = $2`, responseID, checkinID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "checkin.response_deleted",
		WorkspaceID: wsID,
		ProjectID:   ci.ProjectID,
		EntityID:    &checkinID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": responseID})
}
