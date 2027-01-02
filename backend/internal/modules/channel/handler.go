package channel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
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
	maxChannelNameLen      = 120
	maxChannelDescLen      = 1000
	maxMessageBodyLen      = 20000
	maxAttachmentsBytes    = 32 << 10
	maxAttachmentsCount    = 20
	maxAttachmentItemBytes = 4 << 10
	maxAttachmentURLLen    = 2048
	maxAttachmentFieldLen  = 512
	maxAttachmentKeys      = 16
	maxChannelsListLimit   = 500
	maxEmojiRunes          = 32
	maxEmojiBytes          = 128
)

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var nonSlugRe = regexp.MustCompile(`[^a-z0-9_-]+`)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/channels", h.ListChannels)
	r.Post("/workspaces/{wsId}/channels", h.CreateChannel)
	r.Post("/workspaces/{wsId}/channels/dm", h.CreateOrGetDM)
	r.Get("/workspaces/{wsId}/channels/{channelId}", h.GetChannel)
	r.Patch("/workspaces/{wsId}/channels/{channelId}", h.UpdateChannel)
	r.Delete("/workspaces/{wsId}/channels/{channelId}", h.DeleteChannel)

	r.Get("/workspaces/{wsId}/channels/{channelId}/messages", h.ListMessages)
	r.Post("/workspaces/{wsId}/channels/{channelId}/messages", h.CreateMessage)
	r.Patch("/workspaces/{wsId}/channels/{channelId}/messages/{messageId}", h.UpdateMessage)
	r.Delete("/workspaces/{wsId}/channels/{channelId}/messages/{messageId}", h.DeleteMessage)
	r.Post("/workspaces/{wsId}/channels/{channelId}/messages/{messageId}/pin", h.SetPin)
	r.Post("/workspaces/{wsId}/channels/{channelId}/messages/{messageId}/reactions", h.ToggleMessageReaction)
	r.Delete("/workspaces/{wsId}/channels/{channelId}/messages/{messageId}/reactions/{emoji}", h.RemoveMessageReaction)

	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}/reactions", h.ListCommentReactions)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}/reactions", h.AddCommentReaction)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}/reactions", h.RemoveCommentReaction)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}/reactions/{emoji}", h.RemoveCommentReaction)
}

func normalizeSlug(raw, fallbackName string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		s = strings.ToLower(strings.TrimSpace(fallbackName))
	}
	s = strings.ReplaceAll(s, " ", "-")
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-_")
	}
	return s
}

func resolveCreateChannelSlug(rawSlug string, channelID uuid.UUID) (string, error) {
	if strings.TrimSpace(rawSlug) == "" {
		return channelID.String(), nil
	}
	slug := normalizeSlug(rawSlug, "")
	if !slugRe.MatchString(slug) {
		return "", httpx.BadRequest("INVALID_SLUG", "slug must be 1-64 lowercase letters, digits, hyphens, or underscores")
	}
	return slug, nil
}

func validateEmoji(raw string) (string, error) {
	emoji := strings.TrimSpace(raw)
	runes := utf8.RuneCountInString(emoji)
	if runes == 0 || runes > maxEmojiRunes || len(emoji) > maxEmojiBytes {
		return "", httpx.BadRequest("INVALID_EMOJI", "emoji must be between 1 and 32 characters")
	}
	return emoji, nil
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateAttachmentURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return httpx.BadRequest("INVALID_ATTACHMENTS", "attachment url must not be empty")
	}
	if len(s) > maxAttachmentURLLen || hasControlChars(s) {
		return httpx.BadRequest("INVALID_ATTACHMENTS", "attachment url is invalid or too long")
	}
	if strings.HasPrefix(s, "/") {
		if strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
			return httpx.BadRequest("INVALID_ATTACHMENTS", "attachment url scheme is not allowed")
		}
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return httpx.BadRequest("INVALID_ATTACHMENTS", "attachment url must be an http/https URL or relative path")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return httpx.BadRequest("INVALID_ATTACHMENTS", "attachment url scheme must be http, https, or relative /")
	}
	return nil
}

func normalizeAttachments(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return json.RawMessage(`[]`), nil
	}
	if len(raw) > maxAttachmentsBytes {
		return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachments payload is too large")
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachments must be a JSON array")
	}
	if len(arr) > maxAttachmentsCount {
		return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "too many attachments")
	}
	normalized := make([]map[string]any, 0, len(arr))
	for _, elem := range arr {
		if len(elem) > maxAttachmentItemBytes {
			return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment item is too large")
		}
		var item map[string]any
		if err := json.Unmarshal(elem, &item); err != nil || item == nil {
			return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "each attachment must be a JSON object")
		}
		if len(item) > maxAttachmentKeys {
			return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment item has too many fields")
		}
		for k, v := range item {
			if len(k) > 64 {
				return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment field name is too long")
			}
			switch val := v.(type) {
			case nil, bool, float64:
			case string:
				if hasControlChars(val) {
					return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment field contains invalid characters")
				}
				lowerKey := strings.ToLower(k)
				if lowerKey == "url" || strings.HasSuffix(lowerKey, "_url") {
					if err := validateAttachmentURL(val); err != nil {
						return nil, err
					}
					item[k] = strings.TrimSpace(val)
				} else if len(val) > maxAttachmentFieldLen {
					return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment field value is too long")
				}
			default:
				return nil, httpx.BadRequest("INVALID_ATTACHMENTS", "attachment field values must be primitive")
			}
		}
		normalized = append(normalized, item)
	}
	out, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

type channelAccess struct {
	wsRole   string
	canRead  bool
	canWrite bool
	canAdmin bool
}

func effectiveProjectPerms(wsRole, explicitRole string, hasExplicit bool) (canWrite, canAdmin bool) {
	if auth.IsWorkspaceManager(wsRole) {
		return true, true
	}
	if wsRole == auth.RoleGuest {
		return false, false
	}
	if !hasExplicit {
		return true, false
	}
	return explicitRole == auth.ProjectRoleMember || explicitRole == auth.ProjectRoleAdmin,
		explicitRole == auth.ProjectRoleAdmin
}

func canReadProjectChannel(isManager, canAdmin, canWrite, isPrivate, isCreator bool) bool {
	if !isPrivate {
		return true
	}
	return isManager || canAdmin || (canWrite && isCreator)
}

func computeProjectChannelAccess(wsRole string, pa auth.ProjectAccess, isPrivate, isCreator bool) (channelAccess, bool) {
	isManager := auth.IsWorkspaceManager(wsRole)
	if !canReadProjectChannel(isManager, pa.CanAdmin, pa.CanWrite, isPrivate, isCreator) {
		return channelAccess{}, false
	}
	return channelAccess{
		wsRole:   wsRole,
		canRead:  pa.CanRead,
		canWrite: pa.CanWrite,
		canAdmin: isManager || pa.CanAdmin || (pa.CanWrite && isCreator),
	}, true
}

func computeWorkspaceChannelAccess(wsRole string, isPrivate, isCreator bool) (channelAccess, bool) {
	if wsRole == auth.RoleGuest {
		return channelAccess{}, false
	}
	isManager := auth.IsWorkspaceManager(wsRole)
	if isPrivate && !isManager && !isCreator {
		return channelAccess{}, false
	}
	return channelAccess{
		wsRole:   wsRole,
		canRead:  true,
		canWrite: true,
		canAdmin: isManager || isCreator,
	}, true
}

func (h *Handler) fetchChannelAndAccess(ctx context.Context, wsID, channelID, userID uuid.UUID) (Channel, channelAccess, error) {
	var ch Channel
	err := h.db.QueryRow(ctx, `
		SELECT c.id, c.workspace_id, c.project_id, c.name, c.slug, c.description,
		       c.is_private, c.is_archived, c.created_by,
		       (SELECT COUNT(*) FROM channel_messages m WHERE m.channel_id = c.id),
		       c.created_at, c.updated_at
		FROM channels c
		WHERE c.id = $1 AND c.workspace_id = $2
	`, channelID, wsID).Scan(
		&ch.ID, &ch.WorkspaceID, &ch.ProjectID, &ch.Name, &ch.Slug, &ch.Description,
		&ch.IsPrivate, &ch.IsArchived, &ch.CreatedBy, &ch.MessageCount,
		&ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Channel{}, channelAccess{}, httpx.NotFound("channel not found")
		}
		return Channel{}, channelAccess{}, err
	}

	wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
	if err != nil {
		return Channel{}, channelAccess{}, err
	}

	isCreator := ch.CreatedBy != nil && *ch.CreatedBy == userID

	if ch.ProjectID != nil {
		pa, err := auth.GetProjectAccess(ctx, h.db, wsID, *ch.ProjectID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return Channel{}, channelAccess{}, httpx.NotFound("channel not found")
			}
			return Channel{}, channelAccess{}, err
		}
		acc, ok := computeProjectChannelAccess(wsRole, pa, ch.IsPrivate, isCreator)
		if !ok {
			return Channel{}, channelAccess{}, httpx.NotFound("channel not found")
		}
		return ch, acc, nil
	}

	// Workspace-scoped channel (1v1 DM channels use strict 2-participant ACL).
	if isDMChannelSlug(ch.Slug) {
		acc, ok := computeDMChannelAccess(wsRole, ch.Slug, userID)
		if !ok {
			return Channel{}, channelAccess{}, httpx.NotFound("channel not found")
		}
		return ch, acc, nil
	}
	acc, ok := computeWorkspaceChannelAccess(wsRole, ch.IsPrivate, isCreator)
	if !ok {
		return Channel{}, channelAccess{}, httpx.NotFound("channel not found")
	}
	return ch, acc, nil
}

func (h *Handler) ListChannels(w http.ResponseWriter, r *http.Request) {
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
	includeArchived := r.URL.Query().Get("include_archived") == "true"
	limit, offset := httpx.ParsePagination(r, maxChannelsListLimit, maxChannelsListLimit)
	isManager := auth.IsWorkspaceManager(wsRole)
	guestOnlyProjects := wsRole == auth.RoleGuest

	projRoles := make(map[uuid.UUID]string)
	if !isManager && wsRole != auth.RoleGuest {
		roleRows, roleErr := h.db.Query(r.Context(), `
			SELECT pm.project_id, pm.role
			FROM project_members pm
			JOIN projects p ON p.id = pm.project_id
			WHERE p.workspace_id = $1 AND pm.user_id = $2
		`, wsID, principal.UserID)
		if roleErr != nil {
			httpx.WriteError(w, roleErr)
			return
		}
		for roleRows.Next() {
			var pid uuid.UUID
			var role string
			if scanErr := roleRows.Scan(&pid, &role); scanErr != nil {
				roleRows.Close()
				httpx.WriteError(w, scanErr)
				return
			}
			projRoles[pid] = role
		}
		if err := roleRows.Err(); err != nil {
			roleRows.Close()
			httpx.WriteError(w, err)
			return
		}
		roleRows.Close()
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT c.id, c.workspace_id, c.project_id, c.name, c.slug, c.description,
		       c.is_private, c.is_archived, c.created_by,
		       (SELECT COUNT(*) FROM channel_messages m WHERE m.channel_id = c.id),
		       c.created_at, c.updated_at
		FROM channels c
		WHERE c.workspace_id = $1
		  AND ($2::uuid IS NULL OR c.project_id = $2)
		  AND ($3::bool OR c.is_archived = FALSE)
		  AND ($4::bool = FALSE OR c.project_id IS NOT NULL)
		ORDER BY c.is_archived ASC, LOWER(c.name) ASC
		LIMIT $5 OFFSET $6
	`, wsID, projFilter, includeArchived, guestOnlyProjects, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Channel, 0)
	for rows.Next() {
		var ch Channel
		if scanErr := rows.Scan(
			&ch.ID, &ch.WorkspaceID, &ch.ProjectID, &ch.Name, &ch.Slug, &ch.Description,
			&ch.IsPrivate, &ch.IsArchived, &ch.CreatedBy, &ch.MessageCount,
			&ch.CreatedAt, &ch.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		isCreator := ch.CreatedBy != nil && *ch.CreatedBy == principal.UserID
		if ch.ProjectID == nil {
			if isDMChannelSlug(ch.Slug) {
				if _, ok := computeDMChannelAccess(wsRole, ch.Slug, principal.UserID); !ok {
					continue
				}
			} else if _, ok := computeWorkspaceChannelAccess(wsRole, ch.IsPrivate, isCreator); !ok {
				continue
			}
		} else {
			if !allProjects {
				if _, ok := accessible[*ch.ProjectID]; !ok {
					continue
				}
			}
			role, hasExplicit := projRoles[*ch.ProjectID]
			canWrite, canAdmin := effectiveProjectPerms(wsRole, role, hasExplicit)
			if !canReadProjectChannel(isManager, canAdmin, canWrite, ch.IsPrivate, isCreator) {
				continue
			}
		}
		items = append(items, ch)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createChannelRequest struct {
	ProjectID   *uuid.UUID `json:"project_id"`
	Name        string     `json:"name"`
	Slug        string     `json:"slug"`
	Description string     `json:"description"`
	IsPrivate   bool       `json:"is_private"`
}

func (h *Handler) CreateChannel(w http.ResponseWriter, r *http.Request) {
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

	var req createChannelRequest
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
		if !pa.CanWrite {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create channels"))
			return
		}
	} else if wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot create workspace channels"))
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxChannelNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 120 characters"))
		return
	}
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(desc) > maxChannelDescLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description is too long"))
		return
	}

	channelID := id.New()
	slug, err := resolveCreateChannelSlug(req.Slug, channelID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var ch Channel
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO channels (id, workspace_id, project_id, name, slug, description, is_private, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, workspace_id, project_id, name, slug, description, is_private, is_archived, created_by, created_at, updated_at
	`, channelID, wsID, req.ProjectID, name, slug, desc, req.IsPrivate, principal.UserID).Scan(
		&ch.ID, &ch.WorkspaceID, &ch.ProjectID, &ch.Name, &ch.Slug, &ch.Description,
		&ch.IsPrivate, &ch.IsArchived, &ch.CreatedBy, &ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "uq_channels_ws_slug") {
			httpx.WriteError(w, httpx.Conflict("SLUG_EXISTS", "a channel with this slug already exists"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.created",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &ch.ID,
	})
	httpx.WriteJSON(w, http.StatusCreated, ch)
}

func (h *Handler) GetChannel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, _, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, ch)
}

type updateChannelRequest struct {
	Name        *string `json:"name"`
	Slug        *string `json:"slug"`
	Description *string `json:"description"`
	IsPrivate   *bool   `json:"is_private"`
	IsArchived  *bool   `json:"is_archived"`
}

func (h *Handler) UpdateChannel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update channel"))
		return
	}

	var req updateChannelRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > maxChannelNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 120 characters"))
			return
		}
		ch.Name = name
	}
	if req.Slug != nil {
		if isDMChannelSlug(ch.Slug) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SLUG", "direct message channel slug cannot be changed"))
			return
		}
		slug := normalizeSlug(*req.Slug, "")
		if !slugRe.MatchString(slug) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SLUG", "slug must be 1-64 lowercase letters, digits, hyphens, or underscores"))
			return
		}
		ch.Slug = slug
	}
	if req.Description != nil {
		desc := strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(desc) > maxChannelDescLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description is too long"))
			return
		}
		ch.Description = desc
	}
	if req.IsPrivate != nil {
		ch.IsPrivate = *req.IsPrivate
	}
	if req.IsArchived != nil {
		ch.IsArchived = *req.IsArchived
	}

	err = h.db.QueryRow(r.Context(), `
		UPDATE channels
		SET name = $1, slug = $2, description = $3, is_private = $4, is_archived = $5, updated_at = NOW()
		WHERE id = $6 AND workspace_id = $7
		RETURNING updated_at
	`, ch.Name, ch.Slug, ch.Description, ch.IsPrivate, ch.IsArchived, channelID, wsID).Scan(&ch.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "uq_channels_ws_slug") {
			httpx.WriteError(w, httpx.Conflict("SLUG_EXISTS", "a channel with this slug already exists"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.updated",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &ch.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, ch)
}

func (h *Handler) DeleteChannel(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete channel"))
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM channels WHERE id = $1 AND workspace_id = $2`, channelID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.deleted",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &ch.ID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": channelID})
}

func (h *Handler) loadMessageReactions(ctx context.Context, msgIDs []uuid.UUID, viewerID uuid.UUID) (map[uuid.UUID][]ReactionSummary, error) {
	out := make(map[uuid.UUID][]ReactionSummary, len(msgIDs))
	if len(msgIDs) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT message_id, emoji, array_agg(user_id ORDER BY created_at ASC)
		FROM message_reactions
		WHERE message_id = ANY($1)
		GROUP BY message_id, emoji
		ORDER BY emoji ASC
	`, msgIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mid uuid.UUID
		var emoji string
		var uids []uuid.UUID
		if scanErr := rows.Scan(&mid, &emoji, &uids); scanErr != nil {
			return nil, scanErr
		}
		reacted := false
		for _, u := range uids {
			if u == viewerID {
				reacted = true
				break
			}
		}
		out[mid] = append(out[mid], ReactionSummary{
			Emoji:       emoji,
			Count:       len(uids),
			UserIDs:     uids,
			ReactedByMe: reacted,
		})
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func buildMessageSearchClause(rawQ string, startIdx int) (clause string, args []any) {
	q := strings.TrimSpace(rawQ)
	if q == "" {
		return "", nil
	}
	fields := strings.Fields(q)
	seen := make(map[string]struct{}, len(fields))
	parts := make([]string, 0, min(len(fields), 8))
	idx := startIdx
	for _, f := range fields {
		key := strings.ToLower(f)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		parts = append(parts, `m.body ILIKE $`+itoa(idx)+` ESCAPE '\'`)
		args = append(args, "%"+escapeLike(f)+"%")
		idx++
		if len(parts) >= 8 {
			break
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return " AND (" + strings.Join(parts, " AND ") + ")", args
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func (h *Handler) ListMessages(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, _, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 50, 200)
	q := r.URL.Query()
	var parentFilter *uuid.UUID
	topLevelOnly := q.Get("include_replies") != "true"
	if raw := strings.TrimSpace(q.Get("parent_id")); raw != "" {
		pid, pErr := id.Parse(raw)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT_ID", "invalid parent_id"))
			return
		}
		parentFilter = &pid
		topLevelOnly = false
	}
	pinnedOnly := q.Get("pinned") == "true"
	searchQuery := strings.TrimSpace(q.Get("q"))
	if searchQuery != "" && q.Get("parent_id") == "" {
		// Searching inside a channel should find matching thread replies as well.
		topLevelOnly = false
	}

	countArgs := []any{channelID, parentFilter, topLevelOnly, pinnedOnly}
	searchClause, searchArgs := buildMessageSearchClause(searchQuery, len(countArgs)+1)
	countArgs = append(countArgs, searchArgs...)

	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM channel_messages m
		WHERE m.channel_id = $1
		  AND ($2::uuid IS NULL OR m.parent_id = $2)
		  AND ($3::bool = FALSE OR m.parent_id IS NULL)
		  AND ($4::bool = FALSE OR m.is_pinned = TRUE)`+searchClause, countArgs...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	selectArgs := append([]any{}, countArgs...)
	limitIdx := len(selectArgs) + 1
	offsetIdx := limitIdx + 1
	selectArgs = append(selectArgs, limit, offset)

	rows, err := h.db.Query(r.Context(), `
		SELECT m.id, m.channel_id, m.parent_id, m.author_id, m.body, m.attachments,
		       m.is_pinned, m.edited_at, m.created_at, m.updated_at,
		       (SELECT COUNT(*) FROM channel_messages r WHERE r.parent_id = m.id) AS reply_count,
		       u.id, u.name, u.email, u.avatar_color
		FROM channel_messages m
		LEFT JOIN users u ON u.id = m.author_id
		WHERE m.channel_id = $1
		  AND ($2::uuid IS NULL OR m.parent_id = $2)
		  AND ($3::bool = FALSE OR m.parent_id IS NULL)
		  AND ($4::bool = FALSE OR m.is_pinned = TRUE)`+searchClause+`
		ORDER BY m.created_at DESC
		LIMIT $`+itoa(limitIdx)+` OFFSET $`+itoa(offsetIdx), selectArgs...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Message, 0)
	msgIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var (
			m                                      Message
			attBytes                               []byte
			uID                                    *uuid.UUID
			uName, uEmail, uAvatar                 *string
		)
		if scanErr := rows.Scan(
			&m.ID, &m.ChannelID, &m.ParentID, &m.AuthorID, &m.Body, &attBytes,
			&m.IsPinned, &m.EditedAt, &m.CreatedAt, &m.UpdatedAt, &m.ReplyCount,
			&uID, &uName, &uEmail, &uAvatar,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if len(attBytes) == 0 {
			m.Attachments = json.RawMessage(`[]`)
		} else {
			m.Attachments = json.RawMessage(attBytes)
		}
		if uID != nil && uName != nil && uEmail != nil && uAvatar != nil {
			m.Author = &UserSummary{ID: *uID, Name: *uName, Email: *uEmail, AvatarColor: *uAvatar}
		}
		m.Reactions = []ReactionSummary{}
		items = append(items, m)
		msgIDs = append(msgIDs, m.ID)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	reactionsMap, err := h.loadMessageReactions(r.Context(), msgIDs, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for i := range items {
		if rs, ok := reactionsMap[items[i].ID]; ok {
			items[i].Reactions = rs
		}
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

func (h *Handler) fetchMessage(ctx context.Context, channelID, messageID, viewerID uuid.UUID) (Message, error) {
	var (
		m                      Message
		attBytes               []byte
		uID                    *uuid.UUID
		uName, uEmail, uAvatar *string
	)
	err := h.db.QueryRow(ctx, `
		SELECT m.id, m.channel_id, m.parent_id, m.author_id, m.body, m.attachments,
		       m.is_pinned, m.edited_at, m.created_at, m.updated_at,
		       (SELECT COUNT(*) FROM channel_messages r WHERE r.parent_id = m.id) AS reply_count,
		       u.id, u.name, u.email, u.avatar_color
		FROM channel_messages m
		LEFT JOIN users u ON u.id = m.author_id
		WHERE m.id = $1 AND m.channel_id = $2
	`, messageID, channelID).Scan(
		&m.ID, &m.ChannelID, &m.ParentID, &m.AuthorID, &m.Body, &attBytes,
		&m.IsPinned, &m.EditedAt, &m.CreatedAt, &m.UpdatedAt, &m.ReplyCount,
		&uID, &uName, &uEmail, &uAvatar,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Message{}, httpx.NotFound("message not found")
		}
		return Message{}, err
	}
	if len(attBytes) == 0 {
		m.Attachments = json.RawMessage(`[]`)
	} else {
		m.Attachments = json.RawMessage(attBytes)
	}
	if uID != nil && uName != nil && uEmail != nil && uAvatar != nil {
		m.Author = &UserSummary{ID: *uID, Name: *uName, Email: *uEmail, AvatarColor: *uAvatar}
	}
	rs, err := h.loadMessageReactions(ctx, []uuid.UUID{m.ID}, viewerID)
	if err != nil {
		return Message{}, err
	}
	if list, ok := rs[m.ID]; ok {
		m.Reactions = list
	} else {
		m.Reactions = []ReactionSummary{}
	}
	return m, nil
}

type createMessageRequest struct {
	ParentID    *uuid.UUID      `json:"parent_id"`
	Body        string          `json:"body"`
	Attachments json.RawMessage `json:"attachments"`
}

func (h *Handler) CreateMessage(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to post messages"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.BadRequest("CHANNEL_ARCHIVED", "cannot post messages to an archived channel"))
		return
	}

	var req createMessageRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" || utf8.RuneCountInString(body) > maxMessageBodyLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 20000 characters"))
		return
	}
	atts, err := normalizeAttachments(req.Attachments)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.ParentID != nil {
		var exists bool
		if err := h.db.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM channel_messages WHERE id = $1 AND channel_id = $2)
		`, *req.ParentID, channelID).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.NotFound("parent message not found in channel"))
			return
		}
	}

	msgID := id.New()
	_, err = h.db.Exec(r.Context(), `
		INSERT INTO channel_messages (id, channel_id, parent_id, author_id, body, attachments)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, msgID, channelID, req.ParentID, principal.UserID, body, []byte(atts))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	msg, err := h.fetchMessage(r.Context(), channelID, msgID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_created",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	h.notifyChannelMentions(r.Context(), ch, msgID, principal.UserID, acc.wsRole, body, "")
	httpx.WriteJSON(w, http.StatusCreated, msg)
}

type updateMessageRequest struct {
	Body        *string         `json:"body"`
	Attachments json.RawMessage `json:"attachments"`
}

func (h *Handler) UpdateMessage(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	messageID, err := httpx.ParseUUIDParam(r, "messageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update messages"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.Forbidden("CHANNEL_ARCHIVED", "cannot modify messages in an archived channel"))
		return
	}

	var existingAuthor *uuid.UUID
	var existingBody string
	var prevBody string
	var existingAtts []byte
	err = h.db.QueryRow(r.Context(), `
		SELECT author_id, body, attachments FROM channel_messages WHERE id = $1 AND channel_id = $2
	`, messageID, channelID).Scan(&existingAuthor, &existingBody, &existingAtts)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("message not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	prevBody = existingBody
	isAuthor := existingAuthor != nil && *existingAuthor == principal.UserID
	if !isAuthor && !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or channel admin can edit this message"))
		return
	}

	var req updateMessageRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Body != nil {
		body := strings.TrimSpace(*req.Body)
		if body == "" || utf8.RuneCountInString(body) > maxMessageBodyLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "body must be between 1 and 20000 characters"))
			return
		}
		existingBody = body
	}
	if len(req.Attachments) > 0 {
		atts, attErr := normalizeAttachments(req.Attachments)
		if attErr != nil {
			httpx.WriteError(w, attErr)
			return
		}
		existingAtts = []byte(atts)
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE channel_messages
		SET body = $1, attachments = $2, edited_at = NOW(), updated_at = NOW()
		WHERE id = $3 AND channel_id = $4
	`, existingBody, existingAtts, messageID, channelID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	msg, err := h.fetchMessage(r.Context(), channelID, messageID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_updated",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	if req.Body != nil {
		h.notifyChannelMentions(r.Context(), ch, messageID, principal.UserID, acc.wsRole, existingBody, prevBody)
	}
	httpx.WriteJSON(w, http.StatusOK, msg)
}

func (h *Handler) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	messageID, err := httpx.ParseUUIDParam(r, "messageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete messages"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.Forbidden("CHANNEL_ARCHIVED", "cannot delete messages in an archived channel"))
		return
	}

	var existingAuthor *uuid.UUID
	err = h.db.QueryRow(r.Context(), `
		SELECT author_id FROM channel_messages WHERE id = $1 AND channel_id = $2
	`, messageID, channelID).Scan(&existingAuthor)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("message not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	isAuthor := existingAuthor != nil && *existingAuthor == principal.UserID
	if !isAuthor && !acc.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or channel admin can delete this message"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `DELETE FROM channel_messages WHERE id = $1 AND channel_id = $2`, messageID, channelID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_deleted",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": messageID})
}

type pinRequest struct {
	IsPinned bool `json:"is_pinned"`
}

func (h *Handler) SetPin(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	messageID, err := httpx.ParseUUIDParam(r, "messageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to pin messages"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.Forbidden("CHANNEL_ARCHIVED", "cannot pin messages in an archived channel"))
		return
	}

	var req pinRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		UPDATE channel_messages SET is_pinned = $1, updated_at = NOW()
		WHERE id = $2 AND channel_id = $3
	`, req.IsPinned, messageID, channelID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("message not found"))
		return
	}
	msg, err := h.fetchMessage(r.Context(), channelID, messageID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_updated",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	httpx.WriteJSON(w, http.StatusOK, msg)
}

type reactionRequest struct {
	Emoji string `json:"emoji"`
}

func (h *Handler) ToggleMessageReaction(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	messageID, err := httpx.ParseUUIDParam(r, "messageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to react to messages"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.Forbidden("CHANNEL_ARCHIVED", "cannot react to messages in an archived channel"))
		return
	}

	var req reactionRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	emoji, err := validateEmoji(req.Emoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM channel_messages WHERE id = $1 AND channel_id = $2)
	`, messageID, channelID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("message not found"))
		return
	}

	delTag, err := h.db.Exec(r.Context(), `
		DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2 AND emoji = $3
	`, messageID, principal.UserID, emoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	action := "removed"
	if delTag.RowsAffected() == 0 {
		if _, err := h.db.Exec(r.Context(), `
			INSERT INTO message_reactions (message_id, user_id, emoji)
			VALUES ($1, $2, $3)
			ON CONFLICT (message_id, user_id, emoji) DO NOTHING
		`, messageID, principal.UserID, emoji); err != nil {
			httpx.WriteError(w, err)
			return
		}
		action = "added"
	}

	rsMap, err := h.loadMessageReactions(r.Context(), []uuid.UUID{messageID}, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	reactions := rsMap[messageID]
	if reactions == nil {
		reactions = []ReactionSummary{}
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_reacted",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"action":    action,
		"emoji":     emoji,
		"reactions": reactions,
	})
}

func (h *Handler) RemoveMessageReaction(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	channelID, err := httpx.ParseUUIDParam(r, "channelId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	messageID, err := httpx.ParseUUIDParam(r, "messageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rawEmoji, err := url.PathUnescape(chi.URLParam(r, "emoji"))
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_EMOJI", "invalid emoji encoding"))
		return
	}
	emoji, err := validateEmoji(rawEmoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ch, acc, err := h.fetchChannelAndAccess(r.Context(), wsID, channelID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !acc.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify reactions"))
		return
	}
	if ch.IsArchived {
		httpx.WriteError(w, httpx.Forbidden("CHANNEL_ARCHIVED", "cannot modify reactions in an archived channel"))
		return
	}
	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM channel_messages WHERE id = $1 AND channel_id = $2)
	`, messageID, channelID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("message not found"))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2 AND emoji = $3
	`, messageID, principal.UserID, emoji); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rsMap, err := h.loadMessageReactions(r.Context(), []uuid.UUID{messageID}, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	reactions := rsMap[messageID]
	if reactions == nil {
		reactions = []ReactionSummary{}
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "channel.message_reacted",
		WorkspaceID: wsID,
		ProjectID:   ch.ProjectID,
		EntityID:    &channelID,
	})
	httpx.WriteJSON(w, http.StatusOK, reactions)
}

func (h *Handler) ensureIssueComment(ctx context.Context, wsID, projID, issueID, commentID uuid.UUID) error {
	var exists bool
	err := h.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM issue_comments c
			JOIN issues i ON i.id = c.issue_id
			WHERE c.id = $1 AND i.id = $2 AND i.project_id = $3 AND i.workspace_id = $4
		)
	`, commentID, issueID, projID, wsID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("comment not found")
	}
	return nil
}

func (h *Handler) loadCommentReactions(ctx context.Context, commentID, viewerID uuid.UUID) ([]ReactionSummary, error) {
	rows, err := h.db.Query(ctx, `
		SELECT emoji, array_agg(user_id ORDER BY created_at ASC)
		FROM issue_comment_reactions
		WHERE comment_id = $1
		GROUP BY emoji
		ORDER BY emoji ASC
	`, commentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ReactionSummary, 0)
	for rows.Next() {
		var emoji string
		var uids []uuid.UUID
		if scanErr := rows.Scan(&emoji, &uids); scanErr != nil {
			return nil, scanErr
		}
		reacted := false
		for _, u := range uids {
			if u == viewerID {
				reacted = true
				break
			}
		}
		out = append(out, ReactionSummary{
			Emoji:       emoji,
			Count:       len(uids),
			UserIDs:     uids,
			ReactedByMe: reacted,
		})
	}
	return out, rows.Err()
}

func (h *Handler) ListCommentReactions(w http.ResponseWriter, r *http.Request) {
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
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureIssueComment(r.Context(), wsID, projID, issueID, commentID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	reactions, err := h.loadCommentReactions(r.Context(), commentID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, reactions)
}

func (h *Handler) AddCommentReaction(w http.ResponseWriter, r *http.Request) {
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
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to react to comments"))
		return
	}
	if err := h.ensureIssueComment(r.Context(), wsID, projID, issueID, commentID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req reactionRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	emoji, err := validateEmoji(req.Emoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO issue_comment_reactions (comment_id, user_id, emoji)
		VALUES ($1, $2, $3)
		ON CONFLICT (comment_id, user_id, emoji) DO NOTHING
	`, commentID, principal.UserID, emoji); err != nil {
		httpx.WriteError(w, err)
		return
	}

	reactions, err := h.loadCommentReactions(r.Context(), commentID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.comment_reacted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, reactions)
}

func (h *Handler) RemoveCommentReaction(w http.ResponseWriter, r *http.Request) {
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
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify comment reactions"))
		return
	}
	if err := h.ensureIssueComment(r.Context(), wsID, projID, issueID, commentID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawEmoji := chi.URLParam(r, "emoji")
	if rawEmoji != "" {
		var uErr error
		rawEmoji, uErr = url.PathUnescape(rawEmoji)
		if uErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_EMOJI", "invalid emoji encoding"))
			return
		}
	} else {
		rawEmoji = r.URL.Query().Get("emoji")
		if rawEmoji == "" && r.Body != nil && r.ContentLength > 0 {
			var req reactionRequest
			if err := httpx.DecodeJSON(r, &req); err != nil {
				httpx.WriteError(w, err)
				return
			}
			rawEmoji = req.Emoji
		}
	}
	emoji, err := validateEmoji(rawEmoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_comment_reactions WHERE comment_id = $1 AND user_id = $2 AND emoji = $3
	`, commentID, principal.UserID, emoji); err != nil {
		httpx.WriteError(w, err)
		return
	}

	reactions, err := h.loadCommentReactions(r.Context(), commentID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.comment_reacted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, reactions)
}
