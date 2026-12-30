package customfield

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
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
	maxFieldNameLen  = 120
	maxOptionsCount  = 200
	maxTextValueLen  = 10000
	maxURLValueLen   = 2048
	dateLayout       = "2006-01-02"
)

var (
	validFieldTypes = map[string]bool{
		"text":         true,
		"number":       true,
		"date":         true,
		"select":       true,
		"multi_select": true,
		"checkbox":     true,
		"url":          true,
		"user":         true,
	}
	fieldKeyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	nonFieldKeyRe = regexp.MustCompile(`[^a-z0-9_]+`)
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/custom-fields", h.ListDefs)
	r.Post("/workspaces/{wsId}/projects/{projId}/custom-fields", h.CreateDef)
	r.Patch("/workspaces/{wsId}/projects/{projId}/custom-fields/{fieldId}", h.UpdateDef)
	r.Delete("/workspaces/{wsId}/projects/{projId}/custom-fields/{fieldId}", h.DeleteDef)

	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/custom-fields", h.GetIssueValues)
	r.Put("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/custom-fields", h.UpsertIssueValues)
	r.Patch("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/custom-fields", h.UpsertIssueValues)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/custom-fields/{fieldId}", h.DeleteIssueValue)
}

func normalizeFieldKey(raw, fallbackName string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		s = strings.ToLower(strings.TrimSpace(fallbackName))
	}
	s = strings.ReplaceAll(s, " ", "_")
	s = strings.ReplaceAll(s, "-", "_")
	s = nonFieldKeyRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" {
		return ""
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "f_" + s
	}
	if len(s) > 64 {
		s = strings.Trim(s[:64], "_")
	}
	return s
}

func normalizeAndValidateOptions(fieldType string, raw json.RawMessage) (json.RawMessage, error) {
	if fieldType != "select" && fieldType != "multi_select" {
		return json.RawMessage(`[]`), nil
	}
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil, httpx.BadRequest("INVALID_OPTIONS", "select and multi_select fields require non-empty options")
	}
	var generic []json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, httpx.BadRequest("INVALID_OPTIONS", "options must be a JSON array")
	}
	if len(generic) == 0 || len(generic) > maxOptionsCount {
		return nil, httpx.BadRequest("INVALID_OPTIONS", "options must contain between 1 and 200 entries")
	}

	seen := make(map[string]struct{}, len(generic))
	out := make([]SelectOption, 0, len(generic))
	for _, entry := range generic {
		var strVal string
		if err := json.Unmarshal(entry, &strVal); err == nil {
			v := strings.TrimSpace(strVal)
			if v == "" {
				return nil, httpx.BadRequest("INVALID_OPTIONS", "option value cannot be empty")
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, SelectOption{Value: v, Label: v})
			continue
		}
		var obj SelectOption
		if err := json.Unmarshal(entry, &obj); err != nil {
			return nil, httpx.BadRequest("INVALID_OPTIONS", "each option must be a string or {value, label, color} object")
		}
		obj.Value = strings.TrimSpace(obj.Value)
		obj.Label = strings.TrimSpace(obj.Label)
		obj.Color = strings.TrimSpace(obj.Color)
		if obj.Value == "" {
			return nil, httpx.BadRequest("INVALID_OPTIONS", "option value cannot be empty")
		}
		if obj.Label == "" {
			obj.Label = obj.Value
		}
		if len(obj.Value) > 120 || utf8.RuneCountInString(obj.Label) > 120 || len(obj.Color) > 32 {
			return nil, httpx.BadRequest("INVALID_OPTIONS", "option fields exceed maximum length")
		}
		if _, dup := seen[obj.Value]; dup {
			continue
		}
		seen[obj.Value] = struct{}{}
		out = append(out, obj)
	}
	if len(out) == 0 {
		return nil, httpx.BadRequest("INVALID_OPTIONS", "options must contain at least one valid entry")
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func extractOptionValues(options json.RawMessage) map[string]bool {
	allowed := make(map[string]bool)
	var objs []SelectOption
	if err := json.Unmarshal(options, &objs); err == nil {
		for _, o := range objs {
			if o.Value != "" {
				allowed[o.Value] = true
			}
		}
		return allowed
	}
	var strs []string
	if err := json.Unmarshal(options, &strs); err == nil {
		for _, s := range strs {
			if s != "" {
				allowed[s] = true
			}
		}
	}
	return allowed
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

func (h *Handler) validateFieldValue(ctx context.Context, wsID, projID uuid.UUID, def FieldDef, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		if def.IsRequired {
			return nil, httpx.BadRequest("REQUIRED_FIELD", "field "+def.FieldKey+" is required")
		}
		return json.RawMessage(`null`), nil
	}

	switch def.FieldType {
	case "text":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a string")
		}
		if utf8.RuneCountInString(s) > maxTextValueLen {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" is too long")
		}
		if def.IsRequired && strings.TrimSpace(s) == "" {
			return nil, httpx.BadRequest("REQUIRED_FIELD", "field "+def.FieldKey+" is required")
		}
		b, _ := json.Marshal(s)
		return b, nil

	case "number":
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a number")
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a finite number")
		}
		b, _ := json.Marshal(n)
		return b, nil

	case "date":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a YYYY-MM-DD string")
		}
		s = strings.TrimSpace(s)
		if _, err := time.Parse(dateLayout, s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be in YYYY-MM-DD format")
		}
		b, _ := json.Marshal(s)
		return b, nil

	case "select":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a string option")
		}
		allowed := extractOptionValues(def.Options)
		if !allowed[s] {
			return nil, httpx.BadRequest("INVALID_VALUE", "value is not a valid option for field "+def.FieldKey)
		}
		b, _ := json.Marshal(s)
		return b, nil

	case "multi_select":
		var arr []string
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be an array of option strings")
		}
		allowed := extractOptionValues(def.Options)
		seen := make(map[string]struct{}, len(arr))
		dedup := make([]string, 0, len(arr))
		for _, v := range arr {
			if !allowed[v] {
				return nil, httpx.BadRequest("INVALID_VALUE", "value contains an invalid option for field "+def.FieldKey)
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			dedup = append(dedup, v)
		}
		if def.IsRequired && len(dedup) == 0 {
			return nil, httpx.BadRequest("REQUIRED_FIELD", "field "+def.FieldKey+" requires at least one selection")
		}
		b, _ := json.Marshal(dedup)
		return b, nil

	case "checkbox":
		var bv bool
		if err := json.Unmarshal(raw, &bv); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a boolean")
		}
		b, _ := json.Marshal(bv)
		return b, nil

	case "url":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a URL string")
		}
		s = strings.TrimSpace(s)
		if len(s) > maxURLValueLen {
			return nil, httpx.BadRequest("INVALID_VALUE", "URL is too long")
		}
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a valid http or https URL")
		}
		b, _ := json.Marshal(s)
		return b, nil

	case "user":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a user UUID string")
		}
		uid, err := id.Parse(strings.TrimSpace(s))
		if err != nil {
			return nil, httpx.BadRequest("INVALID_VALUE", "field "+def.FieldKey+" must be a valid UUID")
		}
		var (
			wsRole    string
			isPrivate bool
			projRole  *string
		)
		err = h.db.QueryRow(ctx, `
			SELECT wm.role, p.is_private, pm.role
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			JOIN projects p ON p.id = $3 AND p.workspace_id = $1
			LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
		`, wsID, uid, projID).Scan(&wsRole, &isPrivate, &projRole)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, httpx.BadRequest("INVALID_VALUE", "selected user is not an active member with access to this project")
			}
			return nil, err
		}
		if !hasProjectReadAccess(wsRole, isPrivate, projRole) {
			return nil, httpx.BadRequest("INVALID_VALUE", "selected user is not an active member with access to this project")
		}
		b, _ := json.Marshal(uid.String())
		return b, nil

	default:
		return nil, httpx.BadRequest("INVALID_FIELD_TYPE", "unsupported field type")
	}
}

func (h *Handler) ListDefs(w http.ResponseWriter, r *http.Request) {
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
		SELECT id, workspace_id, project_id, name, field_key, field_type, options, is_required, position, created_by, created_at, updated_at
		FROM custom_field_defs
		WHERE workspace_id = $1 AND project_id = $2
		ORDER BY position ASC, created_at ASC
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]FieldDef, 0)
	for rows.Next() {
		var d FieldDef
		var optBytes []byte
		if scanErr := rows.Scan(
			&d.ID, &d.WorkspaceID, &d.ProjectID, &d.Name, &d.FieldKey, &d.FieldType,
			&optBytes, &d.IsRequired, &d.Position, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if len(optBytes) == 0 {
			d.Options = json.RawMessage(`[]`)
		} else {
			d.Options = json.RawMessage(optBytes)
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createDefRequest struct {
	Name       string          `json:"name"`
	FieldKey   string          `json:"field_key"`
	FieldType  string          `json:"field_type"`
	Options    json.RawMessage `json:"options"`
	IsRequired bool            `json:"is_required"`
	Position   string          `json:"position"`
}

func (h *Handler) CreateDef(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to manage custom fields"))
		return
	}

	var req createDefRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxFieldNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 120 characters"))
		return
	}
	fieldType := strings.TrimSpace(req.FieldType)
	if !validFieldTypes[fieldType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_FIELD_TYPE", "invalid field_type"))
		return
	}
	fieldKey := normalizeFieldKey(req.FieldKey, name)
	if !fieldKeyRe.MatchString(fieldKey) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_FIELD_KEY", "field_key must start with a lowercase letter and contain only lowercase letters, digits, and underscores"))
		return
	}
	options, err := normalizeAndValidateOptions(fieldType, req.Options)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pos := strings.TrimSpace(req.Position)
	if pos == "" {
		pos = "a0"
	}
	if len(pos) > 32 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position is too long"))
		return
	}

	defID := id.New()
	var d FieldDef
	var optBytes []byte
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO custom_field_defs (id, workspace_id, project_id, name, field_key, field_type, options, is_required, position, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, workspace_id, project_id, name, field_key, field_type, options, is_required, position, created_by, created_at, updated_at
	`, defID, wsID, projID, name, fieldKey, fieldType, []byte(options), req.IsRequired, pos, principal.UserID).Scan(
		&d.ID, &d.WorkspaceID, &d.ProjectID, &d.Name, &d.FieldKey, &d.FieldType,
		&optBytes, &d.IsRequired, &d.Position, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "uq_custom_field_defs_proj_key") {
			httpx.WriteError(w, httpx.Conflict("FIELD_KEY_EXISTS", "a custom field with this key already exists in the project"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	d.Options = json.RawMessage(optBytes)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "custom_field.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &d.ID,
	})
	httpx.WriteJSON(w, http.StatusCreated, d)
}

type updateDefRequest struct {
	Name       *string         `json:"name"`
	Options    json.RawMessage `json:"options"`
	IsRequired *bool           `json:"is_required"`
	Position   *string         `json:"position"`
}

func (h *Handler) UpdateDef(w http.ResponseWriter, r *http.Request) {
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
	fieldID, err := httpx.ParseUUIDParam(r, "fieldId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to update custom fields"))
		return
	}

	var d FieldDef
	var optBytes []byte
	err = h.db.QueryRow(r.Context(), `
		SELECT id, workspace_id, project_id, name, field_key, field_type, options, is_required, position, created_by, created_at, updated_at
		FROM custom_field_defs
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, fieldID, projID, wsID).Scan(
		&d.ID, &d.WorkspaceID, &d.ProjectID, &d.Name, &d.FieldKey, &d.FieldType,
		&optBytes, &d.IsRequired, &d.Position, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("custom field not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	d.Options = json.RawMessage(optBytes)

	var req updateDefRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > maxFieldNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 120 characters"))
			return
		}
		d.Name = name
	}
	if len(req.Options) > 0 {
		opts, oErr := normalizeAndValidateOptions(d.FieldType, req.Options)
		if oErr != nil {
			httpx.WriteError(w, oErr)
			return
		}
		d.Options = opts
	}
	if req.IsRequired != nil {
		d.IsRequired = *req.IsRequired
	}
	if req.Position != nil {
		pos := strings.TrimSpace(*req.Position)
		if pos == "" || len(pos) > 32 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_POSITION", "position must be 1-32 characters"))
			return
		}
		d.Position = pos
	}

	err = h.db.QueryRow(r.Context(), `
		UPDATE custom_field_defs
		SET name = $1, options = $2, is_required = $3, position = $4, updated_at = NOW()
		WHERE id = $5 AND project_id = $6 AND workspace_id = $7
		RETURNING updated_at
	`, d.Name, []byte(d.Options), d.IsRequired, d.Position, fieldID, projID, wsID).Scan(&d.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "custom_field.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &d.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, d)
}

func (h *Handler) DeleteDef(w http.ResponseWriter, r *http.Request) {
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
	fieldID, err := httpx.ParseUUIDParam(r, "fieldId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to delete custom fields"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM custom_field_defs WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, fieldID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("custom field not found"))
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "custom_field.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &fieldID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": fieldID})
}

func (h *Handler) ensureIssue(ctx context.Context, wsID, projID, issueID uuid.UUID) error {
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

func (h *Handler) fetchIssueValues(ctx context.Context, wsID, projID, issueID uuid.UUID) ([]IssueFieldValue, error) {
	rows, err := h.db.Query(ctx, `
		SELECT d.id, d.field_key, d.name, d.field_type, d.options, d.is_required, d.position,
		       v.value, v.updated_by, v.updated_at
		FROM custom_field_defs d
		LEFT JOIN custom_field_values v ON v.field_id = d.id AND v.issue_id = $3
		WHERE d.workspace_id = $1 AND d.project_id = $2
		ORDER BY d.position ASC, d.created_at ASC
	`, wsID, projID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]IssueFieldValue, 0)
	for rows.Next() {
		var item IssueFieldValue
		var optBytes, valBytes []byte
		if scanErr := rows.Scan(
			&item.FieldID, &item.FieldKey, &item.Name, &item.FieldType,
			&optBytes, &item.IsRequired, &item.Position,
			&valBytes, &item.UpdatedBy, &item.UpdatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		if len(optBytes) == 0 {
			item.Options = json.RawMessage(`[]`)
		} else {
			item.Options = json.RawMessage(optBytes)
		}
		if len(valBytes) == 0 {
			item.Value = json.RawMessage(`null`)
		} else {
			item.Value = json.RawMessage(valBytes)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (h *Handler) GetIssueValues(w http.ResponseWriter, r *http.Request) {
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
	if err := h.ensureIssue(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	items, err := h.fetchIssueValues(r.Context(), wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type upsertValueEntry struct {
	FieldID uuid.UUID       `json:"field_id"`
	Value   json.RawMessage `json:"value"`
}

type upsertValuesRequest struct {
	Values []upsertValueEntry `json:"values"`
}

func (h *Handler) UpsertIssueValues(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update custom field values"))
		return
	}
	if err := h.ensureIssue(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req upsertValuesRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(req.Values) == 0 {
		items, err := h.fetchIssueValues(r.Context(), wsID, projID, issueID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, items)
		return
	}
	if len(req.Values) > 200 {
		httpx.WriteError(w, httpx.BadRequest("TOO_MANY_VALUES", "maximum 200 field values per batch"))
		return
	}

	fieldIDs := make([]uuid.UUID, 0, len(req.Values))
	for _, v := range req.Values {
		fieldIDs = append(fieldIDs, v.FieldID)
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, name, field_key, field_type, options, is_required
		FROM custom_field_defs
		WHERE workspace_id = $1 AND project_id = $2 AND id = ANY($3)
	`, wsID, projID, fieldIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defs := make(map[uuid.UUID]FieldDef, len(req.Values))
	for rows.Next() {
		var d FieldDef
		var optBytes []byte
		if scanErr := rows.Scan(&d.ID, &d.WorkspaceID, &d.ProjectID, &d.Name, &d.FieldKey, &d.FieldType, &optBytes, &d.IsRequired); scanErr != nil {
			rows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		d.Options = json.RawMessage(optBytes)
		defs[d.ID] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	validated := make(map[uuid.UUID]json.RawMessage, len(req.Values))
	for _, entry := range req.Values {
		def, ok := defs[entry.FieldID]
		if !ok {
			httpx.WriteError(w, httpx.NotFound("custom field not found in project"))
			return
		}
		val, vErr := h.validateFieldValue(r.Context(), wsID, projID, def, entry.Value)
		if vErr != nil {
			httpx.WriteError(w, vErr)
			return
		}
		validated[entry.FieldID] = val
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for fieldID, val := range validated {
		if string(val) == "null" {
			if _, err := tx.Exec(ctx, `
				DELETE FROM custom_field_values WHERE issue_id = $1 AND field_id = $2
			`, issueID, fieldID); err != nil {
				httpx.WriteError(w, err)
				return
			}
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO custom_field_values (issue_id, field_id, value, updated_by, updated_at)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (issue_id, field_id)
			DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		`, issueID, fieldID, []byte(val), principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	items, err := h.fetchIssueValues(ctx, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) DeleteIssueValue(w http.ResponseWriter, r *http.Request) {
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
	fieldID, err := httpx.ParseUUIDParam(r, "fieldId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to clear custom field value"))
		return
	}
	if err := h.ensureIssue(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var isRequired bool
	err = h.db.QueryRow(r.Context(), `
		SELECT is_required FROM custom_field_defs WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, fieldID, projID, wsID).Scan(&isRequired)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("custom field not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if isRequired {
		httpx.WriteError(w, httpx.BadRequest("REQUIRED_FIELD", "cannot clear a required custom field"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM custom_field_values WHERE issue_id = $1 AND field_id = $2
	`, issueID, fieldID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "field_id": fieldID})
}
