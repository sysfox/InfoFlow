package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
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
	maxRuleNameLen = 160
	maxRuleDescLen = 1000
	maxConditions  = 32
	maxActions     = 16
	maxListRules   = 500
)

var (
	validTriggers = map[string]bool{
		"issue.created":       true,
		"issue.updated":       true,
		"issue.state_changed": true,
		"issue.assigned":      true,
		"issue.commented":     true,
		"intake.created":      true,
		"cycle.completed":     true,
		"schedule":            true,
	}
	validOps = map[string]bool{
		"eq":  true,
		"neq": true,
		"in":  true,
	}
	validActionTypes = map[string]bool{
		"assign":       true,
		"set_state":    true,
		"set_priority": true,
		"add_label":    true,
		"notify":       true,
		"webhook":      true,
	}
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(h.denyGuests)
		r.Get("/workspaces/{wsId}/automations", h.ListRules)
		r.Post("/workspaces/{wsId}/automations", h.CreateRule)
		r.Get("/workspaces/{wsId}/automations/{ruleId}", h.GetRule)
		r.Patch("/workspaces/{wsId}/automations/{ruleId}", h.UpdateRule)
		r.Delete("/workspaces/{wsId}/automations/{ruleId}", h.DeleteRule)
		r.Post("/workspaces/{wsId}/automations/{ruleId}/toggle", h.ToggleRule)
		r.Post("/workspaces/{wsId}/automations/{ruleId}/test", h.TestRule)
		r.Get("/workspaces/{wsId}/automations/{ruleId}/logs", h.ListRuleLogs)
	})
}

// denyGuests rejects workspace guests on every automation route.
func (h *Handler) denyGuests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot access automation rules"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

const redactedWebhookPath = "/***"

// redactWebhookURL keeps only scheme and host of an outbound webhook URL; path, query and
// userinfo routinely carry credentials (tokens, signing keys).
func redactWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "***"
	}
	return u.Scheme + "://" + u.Host + redactedWebhookPath
}

// redactActionsJSON masks actions[].params.url of webhook actions.
func redactActionsJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var acts []Action
	if err := json.Unmarshal(raw, &acts); err != nil {
		return json.RawMessage(`[]`)
	}
	changed := false
	for i := range acts {
		if acts[i].Type != "webhook" || acts[i].Params == nil {
			continue
		}
		if v, ok := acts[i].Params["url"]; ok {
			s, _ := v.(string)
			acts[i].Params["url"] = redactWebhookURL(s)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	b, err := json.Marshal(acts)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return json.RawMessage(b)
}

// ruleRedactor masks webhook URLs in rules the caller is not allowed to administer.
type ruleRedactor struct {
	h         *Handler
	ctx       context.Context
	wsID      uuid.UUID
	userID    uuid.UUID
	wsManager bool
	projAdmin map[uuid.UUID]bool
}

func (h *Handler) newRuleRedactor(ctx context.Context, wsID, userID uuid.UUID, wsRole string) *ruleRedactor {
	return &ruleRedactor{h: h, ctx: ctx, wsID: wsID, userID: userID, wsManager: auth.IsWorkspaceManager(wsRole), projAdmin: map[uuid.UUID]bool{}}
}

func (rr *ruleRedactor) canSeeSecrets(projID *uuid.UUID) bool {
	if rr.wsManager {
		return true
	}
	if projID == nil {
		return false
	}
	if v, ok := rr.projAdmin[*projID]; ok {
		return v
	}
	pa, err := auth.GetProjectAccess(rr.ctx, rr.h.db, rr.wsID, *projID, rr.userID)
	ok := err == nil && pa.CanAdmin
	rr.projAdmin[*projID] = ok
	return ok
}

func (rr *ruleRedactor) apply(rule *Rule) {
	if !rr.canSeeSecrets(rule.ProjectID) {
		rule.Actions = redactActionsJSON(rule.Actions)
	}
}

func validateConditions(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return json.RawMessage(`[]`), nil
	}
	var conds []Condition
	if err := json.Unmarshal(raw, &conds); err != nil {
		return nil, httpx.BadRequest("INVALID_CONDITIONS", "conditions must be a JSON array")
	}
	if len(conds) > maxConditions {
		return nil, httpx.BadRequest("INVALID_CONDITIONS", "too many conditions (max 32)")
	}
	for i := range conds {
		conds[i].Field = strings.TrimSpace(conds[i].Field)
		conds[i].Op = strings.ToLower(strings.TrimSpace(conds[i].Op))
		if conds[i].Field == "" || len(conds[i].Field) > 64 {
			return nil, httpx.BadRequest("INVALID_CONDITIONS", "each condition must specify a valid field")
		}
		if !validOps[conds[i].Op] {
			return nil, httpx.BadRequest("INVALID_CONDITIONS", "condition op must be one of eq, neq, in")
		}
		if conds[i].Op == "in" {
			if _, ok := conds[i].Value.([]any); !ok {
				return nil, httpx.BadRequest("INVALID_CONDITIONS", "condition op 'in' requires an array value")
			}
		}
	}
	b, err := json.Marshal(conds)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func parseAndValidateActions(ctx context.Context, raw json.RawMessage) ([]Action, []byte, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return []Action{}, []byte(`[]`), nil
	}
	var acts []Action
	if err := json.Unmarshal(raw, &acts); err != nil {
		return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "actions must be a JSON array")
	}
	if len(acts) > maxActions {
		return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "too many actions (max 16)")
	}
	for i := range acts {
		acts[i].Type = strings.TrimSpace(acts[i].Type)
		if !validActionTypes[acts[i].Type] {
			return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "unsupported action type: "+acts[i].Type)
		}
		switch acts[i].Type {
		case "webhook":
			rawURL := paramString(acts[i].Params, "url")
			safeURL, err := validateWebhookURL(ctx, rawURL)
			if err != nil {
				return nil, nil, httpx.BadRequest("WEBHOOK_BLOCKED", err.Error())
			}
			if acts[i].Params == nil {
				acts[i].Params = map[string]any{}
			}
			acts[i].Params["url"] = safeURL
		case "set_priority":
			p := strings.ToLower(paramString(acts[i].Params, "priority"))
			if !validPriorities[p] {
				return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "set_priority requires a valid priority")
			}
		case "set_state":
			if _, err := id.Parse(paramString(acts[i].Params, "state_id")); err != nil {
				return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "set_state requires a valid state_id UUID")
			}
		case "add_label":
			if _, err := id.Parse(paramString(acts[i].Params, "label_id")); err != nil {
				return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "add_label requires a valid label_id UUID")
			}
		case "assign":
			rawUser := paramString(acts[i].Params, "user_id")
			if rawUser != "" && !strings.EqualFold(rawUser, "unassigned") {
				if _, err := id.Parse(rawUser); err != nil {
					return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "assign requires a valid user_id UUID or 'unassigned'")
				}
			}
		case "notify":
			rawUser := paramString(acts[i].Params, "user_id")
			if rawUser != "" {
				if _, err := id.Parse(rawUser); err != nil {
					return nil, nil, httpx.BadRequest("INVALID_ACTIONS", "notify user_id must be a valid UUID")
				}
			}
		}
	}
	b, err := json.Marshal(acts)
	if err != nil {
		return nil, nil, err
	}
	return acts, b, nil
}

func (h *Handler) validateActionRefs(ctx context.Context, wsID uuid.UUID, projID *uuid.UUID, acts []Action) error {
	for _, act := range acts {
		switch act.Type {
		case "set_state":
			stateID, err := id.Parse(paramString(act.Params, "state_id"))
			if err != nil {
				return httpx.BadRequest("INVALID_ACTIONS", "set_state requires a valid state_id UUID")
			}
			var exists bool
			if projID != nil {
				err = h.db.QueryRow(ctx, `
					SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)
				`, stateID, *projID).Scan(&exists)
			} else {
				err = h.db.QueryRow(ctx, `
					SELECT EXISTS(
						SELECT 1 FROM states s
						JOIN projects p ON p.id = s.project_id
						WHERE s.id = $1 AND p.workspace_id = $2
					)
				`, stateID, wsID).Scan(&exists)
			}
			if err != nil {
				return err
			}
			if !exists {
				return httpx.BadRequest("INVALID_STATE", "state_id does not belong to this scope")
			}
		case "add_label":
			labelID, err := id.Parse(paramString(act.Params, "label_id"))
			if err != nil {
				return httpx.BadRequest("INVALID_ACTIONS", "add_label requires a valid label_id UUID")
			}
			var exists bool
			if projID != nil {
				err = h.db.QueryRow(ctx, `
					SELECT EXISTS(SELECT 1 FROM labels WHERE id = $1 AND project_id = $2)
				`, labelID, *projID).Scan(&exists)
			} else {
				err = h.db.QueryRow(ctx, `
					SELECT EXISTS(
						SELECT 1 FROM labels l
						JOIN projects p ON p.id = l.project_id
						WHERE l.id = $1 AND p.workspace_id = $2
					)
				`, labelID, wsID).Scan(&exists)
			}
			if err != nil {
				return err
			}
			if !exists {
				return httpx.BadRequest("INVALID_LABEL", "label_id does not belong to this scope")
			}
		case "assign", "notify":
			rawUser := paramString(act.Params, "user_id")
			if rawUser == "" || (act.Type == "assign" && strings.EqualFold(rawUser, "unassigned")) {
				continue
			}
			uid, err := id.Parse(rawUser)
			if err != nil {
				return httpx.BadRequest("INVALID_USER", act.Type+" requires a valid user_id UUID")
			}
			err = verifyTargetAccess(
				ctx,
				wsID,
				projID,
				uid,
				func(c context.Context, wID, uID uuid.UUID) (bool, error) {
					return isActiveWorkspaceMember(c, h.db, wID, uID)
				},
				func(c context.Context, wID, pID, uID uuid.UUID) (auth.ProjectAccess, error) {
					return auth.GetProjectAccess(c, h.db, wID, pID, uID)
				},
			)
			if err != nil {
				if errors.Is(err, errInactiveOrNonMember) {
					return httpx.BadRequest("INVALID_USER", act.Type+" user_id is not an active workspace member")
				}
				if errors.Is(err, errNoProjectAccess) {
					return httpx.BadRequest("INVALID_USER", act.Type+" user_id does not have access to this project")
				}
				return err
			}
		}
	}
	return nil
}

func (h *Handler) checkRuleAccess(ctx context.Context, wsID uuid.UUID, projID *uuid.UUID, userID uuid.UUID, requireAdmin bool) error {
	wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
	if err != nil {
		return err
	}
	if projID != nil {
		pa, err := auth.GetProjectAccess(ctx, h.db, wsID, *projID, userID)
		if err != nil {
			return err
		}
		if requireAdmin && !pa.CanAdmin {
			return httpx.Forbidden("FORBIDDEN", "project admin permissions required to manage automation rules")
		}
		return nil
	}
	if requireAdmin {
		if !auth.IsWorkspaceManager(wsRole) {
			return httpx.Forbidden("FORBIDDEN", "workspace admin permissions required to manage workspace automation rules")
		}
		return nil
	}
	if wsRole == auth.RoleGuest {
		return httpx.Forbidden("FORBIDDEN", "guests cannot view workspace automation rules")
	}
	return nil
}

func (h *Handler) fetchRule(ctx context.Context, wsID, ruleID uuid.UUID) (Rule, error) {
	var r Rule
	var condBytes, actBytes []byte
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, name, description, trigger_event,
		       conditions, actions, is_enabled, run_count, last_run_at, created_by, created_at, updated_at
		FROM automation_rules
		WHERE id = $1 AND workspace_id = $2
	`, ruleID, wsID).Scan(
		&r.ID, &r.WorkspaceID, &r.ProjectID, &r.Name, &r.Description, &r.TriggerEvent,
		&condBytes, &actBytes, &r.IsEnabled, &r.RunCount, &r.LastRunAt, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Rule{}, httpx.NotFound("automation rule not found")
		}
		return Rule{}, err
	}
	r.Conditions = json.RawMessage(condBytes)
	r.Actions = json.RawMessage(actBytes)
	return r, nil
}

func (h *Handler) ListRules(w http.ResponseWriter, r *http.Request) {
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

	accessibleIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		accessibleIDs = append(accessibleIDs, pid)
	}
	limit, _ := httpx.ParsePagination(r, maxListRules, maxListRules)
	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, name, description, trigger_event,
		       conditions, actions, is_enabled, run_count, last_run_at, created_by, created_at, updated_at
		FROM automation_rules
		WHERE workspace_id = $1
		  AND ($2::uuid IS NULL OR project_id = $2)
		  AND (
		        (project_id IS NULL AND $4::bool = FALSE)
		        OR (project_id IS NOT NULL AND ($5::bool OR project_id = ANY($6::uuid[])))
		  )
		ORDER BY created_at DESC
		LIMIT $3
	`, wsID, projFilter, limit, wsRole == auth.RoleGuest, allProjects, accessibleIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	redactor := h.newRuleRedactor(r.Context(), wsID, principal.UserID, wsRole)
	items := make([]Rule, 0)
	for rows.Next() {
		var rule Rule
		var condBytes, actBytes []byte
		if scanErr := rows.Scan(
			&rule.ID, &rule.WorkspaceID, &rule.ProjectID, &rule.Name, &rule.Description, &rule.TriggerEvent,
			&condBytes, &actBytes, &rule.IsEnabled, &rule.RunCount, &rule.LastRunAt, &rule.CreatedBy, &rule.CreatedAt, &rule.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if rule.ProjectID == nil {
			if wsRole == auth.RoleGuest {
				continue
			}
		} else if !allProjects {
			if _, ok := accessible[*rule.ProjectID]; !ok {
				continue
			}
		}
		rule.Conditions = json.RawMessage(condBytes)
		rule.Actions = json.RawMessage(actBytes)
		redactor.apply(&rule)
		items = append(items, rule)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createRuleRequest struct {
	ProjectID    *uuid.UUID      `json:"project_id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	TriggerEvent string          `json:"trigger_event"`
	Conditions   json.RawMessage `json:"conditions"`
	Actions      json.RawMessage `json:"actions"`
	IsEnabled    *bool           `json:"is_enabled"`
}

func (h *Handler) CreateRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	var req createRuleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, req.ProjectID, principal.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxRuleNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 160 characters"))
		return
	}
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(desc) > maxRuleDescLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description is too long"))
		return
	}
	trigger := strings.TrimSpace(req.TriggerEvent)
	if !validTriggers[trigger] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TRIGGER", "unsupported trigger_event"))
		return
	}
	conds, err := validateConditions(req.Conditions)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	parsedActs, acts, err := parseAndValidateActions(r.Context(), req.Actions)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.validateActionRefs(r.Context(), wsID, req.ProjectID, parsedActs); err != nil {
		httpx.WriteError(w, err)
		return
	}
	isEnabled := true
	if req.IsEnabled != nil {
		isEnabled = *req.IsEnabled
	}

	ruleID := id.New()
	var rule Rule
	var condBytes, actBytes []byte
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO automation_rules (id, workspace_id, project_id, name, description, trigger_event, conditions, actions, is_enabled, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, workspace_id, project_id, name, description, trigger_event, conditions, actions, is_enabled, run_count, last_run_at, created_by, created_at, updated_at
	`, ruleID, wsID, req.ProjectID, name, desc, trigger, []byte(conds), []byte(acts), isEnabled, principal.UserID).Scan(
		&rule.ID, &rule.WorkspaceID, &rule.ProjectID, &rule.Name, &rule.Description, &rule.TriggerEvent,
		&condBytes, &actBytes, &rule.IsEnabled, &rule.RunCount, &rule.LastRunAt, &rule.CreatedBy, &rule.CreatedAt, &rule.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rule.Conditions = json.RawMessage(condBytes)
	rule.Actions = json.RawMessage(actBytes)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "automation.created",
		WorkspaceID: wsID,
		ProjectID:   rule.ProjectID,
		EntityID:    &rule.ID,
	})
	httpx.WriteJSON(w, http.StatusCreated, rule)
}

func (h *Handler) GetRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, false); err != nil {
		httpx.WriteError(w, err)
		return
	}
	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.newRuleRedactor(r.Context(), wsID, principal.UserID, wsRole).apply(&rule)
	httpx.WriteJSON(w, http.StatusOK, rule)
}

type updateRuleRequest struct {
	Name         *string         `json:"name"`
	Description  *string         `json:"description"`
	TriggerEvent *string         `json:"trigger_event"`
	Conditions   json.RawMessage `json:"conditions"`
	Actions      json.RawMessage `json:"actions"`
	IsEnabled    *bool           `json:"is_enabled"`
}

func (h *Handler) UpdateRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateRuleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > maxRuleNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 160 characters"))
			return
		}
		rule.Name = name
	}
	if req.Description != nil {
		desc := strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(desc) > maxRuleDescLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description is too long"))
			return
		}
		rule.Description = desc
	}
	if req.TriggerEvent != nil {
		trigger := strings.TrimSpace(*req.TriggerEvent)
		if !validTriggers[trigger] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TRIGGER", "unsupported trigger_event"))
			return
		}
		rule.TriggerEvent = trigger
	}
	if len(req.Conditions) > 0 {
		conds, cErr := validateConditions(req.Conditions)
		if cErr != nil {
			httpx.WriteError(w, cErr)
			return
		}
		rule.Conditions = conds
	}
	if len(req.Actions) > 0 {
		parsedActs, acts, aErr := parseAndValidateActions(r.Context(), req.Actions)
		if aErr != nil {
			httpx.WriteError(w, aErr)
			return
		}
		if rErr := h.validateActionRefs(r.Context(), wsID, rule.ProjectID, parsedActs); rErr != nil {
			httpx.WriteError(w, rErr)
			return
		}
		rule.Actions = json.RawMessage(acts)
	}
	if req.IsEnabled != nil {
		rule.IsEnabled = *req.IsEnabled
	}

	err = h.db.QueryRow(r.Context(), `
		UPDATE automation_rules
		SET name = $1, description = $2, trigger_event = $3, conditions = $4, actions = $5, is_enabled = $6, updated_at = NOW()
		WHERE id = $7 AND workspace_id = $8
		RETURNING updated_at
	`, rule.Name, rule.Description, rule.TriggerEvent, []byte(rule.Conditions), []byte(rule.Actions), rule.IsEnabled, ruleID, wsID).Scan(&rule.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "automation.updated",
		WorkspaceID: wsID,
		ProjectID:   rule.ProjectID,
		EntityID:    &rule.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, rule)
}

func (h *Handler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM automation_rules WHERE id = $1 AND workspace_id = $2`, ruleID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "automation.deleted",
		WorkspaceID: wsID,
		ProjectID:   rule.ProjectID,
		EntityID:    &rule.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": ruleID})
}

type toggleRequest struct {
	IsEnabled *bool `json:"is_enabled"`
}

func (h *Handler) ToggleRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	next := !rule.IsEnabled
	if r.Body != nil && r.ContentLength > 0 {
		var req toggleRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if req.IsEnabled != nil {
			next = *req.IsEnabled
		}
	}
	rule.IsEnabled = next
	if err := h.db.QueryRow(r.Context(), `
		UPDATE automation_rules SET is_enabled = $1, updated_at = NOW()
		WHERE id = $2 AND workspace_id = $3
		RETURNING updated_at
	`, next, ruleID, wsID).Scan(&rule.UpdatedAt); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "automation.updated",
		WorkspaceID: wsID,
		ProjectID:   rule.ProjectID,
		EntityID:    &rule.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, rule)
}

type testRuleRequest struct {
	IssueID *uuid.UUID     `json:"issue_id"`
	Data    map[string]any `json:"data"`
}

func (h *Handler) TestRule(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req testRuleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	data := make(map[string]any)
	if req.IssueID != nil {
		var (
			title, priority string
			stateID         uuid.UUID
			projID          uuid.UUID
			assigneeID      *uuid.UUID
			reporterID      uuid.UUID
		)
		err := h.db.QueryRow(r.Context(), `
			SELECT project_id, title, priority, state_id, assignee_id, reporter_id
			FROM issues
			WHERE id = $1 AND workspace_id = $2
		`, *req.IssueID, wsID).Scan(&projID, &title, &priority, &stateID, &assigneeID, &reporterID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.NotFound("issue not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		data["title"] = title
		data["priority"] = priority
		data["state_id"] = stateID.String()
		data["project_id"] = projID.String()
		data["reporter_id"] = reporterID.String()
		if assigneeID != nil {
			data["assignee_id"] = assigneeID.String()
		} else {
			data["assignee_id"] = ""
		}
	}
	for k, v := range req.Data {
		data[k] = v
	}

	var conds []Condition
	if len(rule.Conditions) > 0 {
		_ = json.Unmarshal(rule.Conditions, &conds)
	}
	var actions []Action
	if len(rule.Actions) > 0 {
		_ = json.Unmarshal(rule.Actions, &actions)
	}
	if actions == nil {
		actions = []Action{}
	}
	matched, results := evaluateConditions(conds, data)
	httpx.WriteJSON(w, http.StatusOK, TestResult{
		RuleID:           rule.ID,
		Matched:          matched,
		ConditionResults: results,
		PlannedActions:   actions,
	})
}

func (h *Handler) ListRuleLogs(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ruleID, err := httpx.ParseUUIDParam(r, "ruleId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rule, err := h.fetchRule(r.Context(), wsID, ruleID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRuleAccess(r.Context(), wsID, rule.ProjectID, principal.UserID, false); err != nil {
		httpx.WriteError(w, err)
		return
	}

	accessible, allProjects, _, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	accessibleIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		accessibleIDs = append(accessibleIDs, pid)
	}

	limit, offset := httpx.ParsePagination(r, 50, 200)
	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM automation_logs l
		LEFT JOIN issues i ON i.id = l.issue_id
		WHERE l.rule_id = $1 AND l.workspace_id = $2
		  AND (l.issue_id IS NULL OR $3::bool OR i.project_id = ANY($4::uuid[]))
	`, ruleID, wsID, allProjects, accessibleIDs).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT l.id, l.rule_id, l.workspace_id, l.issue_id, l.trigger_event, l.status, l.summary, l.error_message, l.duration_ms, l.executed_at
		FROM automation_logs l
		LEFT JOIN issues i ON i.id = l.issue_id
		WHERE l.rule_id = $1 AND l.workspace_id = $2
		  AND (l.issue_id IS NULL OR $3::bool OR i.project_id = ANY($4::uuid[]))
		ORDER BY l.executed_at DESC
		LIMIT $5 OFFSET $6
	`, ruleID, wsID, allProjects, accessibleIDs, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]ExecutionLog, 0)
	for rows.Next() {
		var l ExecutionLog
		if scanErr := rows.Scan(
			&l.ID, &l.RuleID, &l.WorkspaceID, &l.IssueID, &l.TriggerEvent,
			&l.Status, &l.Summary, &l.ErrorMessage, &l.DurationMS, &l.ExecutedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}
