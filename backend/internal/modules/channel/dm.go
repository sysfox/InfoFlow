package channel

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const dmSlugPrefix = "dm:"

// dmChannelSlug returns a canonical, order-independent slug for a 1v1 DM channel.
func dmChannelSlug(a, b uuid.UUID) string {
	sa, sb := a.String(), b.String()
	if sa > sb {
		sa, sb = sb, sa
	}
	return dmSlugPrefix + sa + ":" + sb
}

// isDMChannelSlug reports whether slug identifies a 1v1 DM channel.
func isDMChannelSlug(slug string) bool {
	return strings.HasPrefix(slug, dmSlugPrefix)
}

// parseDMParticipants parses "dm:<uuid1>:<uuid2>" into the two participant UUIDs.
func parseDMParticipants(slug string) (uuid.UUID, uuid.UUID, bool) {
	if !strings.HasPrefix(slug, dmSlugPrefix) {
		return uuid.Nil, uuid.Nil, false
	}
	rest := strings.TrimPrefix(slug, dmSlugPrefix)
	aStr, bStr, ok := strings.Cut(rest, ":")
	if !ok || strings.Contains(bStr, ":") {
		return uuid.Nil, uuid.Nil, false
	}
	a, err := uuid.Parse(aStr)
	if err != nil {
		return uuid.Nil, uuid.Nil, false
	}
	b, err := uuid.Parse(bStr)
	if err != nil {
		return uuid.Nil, uuid.Nil, false
	}
	return a, b, true
}

func isDMParticipant(slug string, userID uuid.UUID) bool {
	a, b, ok := parseDMParticipants(slug)
	if !ok {
		return false
	}
	return userID == a || userID == b
}

// computeDMChannelAccess enforces strict 2-participant isolation on 1v1 DM channels.
func computeDMChannelAccess(wsRole, slug string, userID uuid.UUID) (channelAccess, bool) {
	if wsRole == auth.RoleGuest {
		return channelAccess{}, false
	}
	if !isDMParticipant(slug, userID) {
		return channelAccess{}, false
	}
	return channelAccess{
		wsRole:   wsRole,
		canRead:  true,
		canWrite: true,
		canAdmin: true,
	}, true
}

type createDMRequest struct {
	TargetUserID uuid.UUID `json:"target_user_id"`
}

func validateDMRequest(callerID, targetID uuid.UUID, callerWSRole string) error {
	if callerWSRole == auth.RoleGuest {
		return httpx.Forbidden("FORBIDDEN", "guests cannot create direct message channels")
	}
	if targetID == uuid.Nil {
		return httpx.BadRequest("INVALID_TARGET_USER", "target_user_id is required")
	}
	if targetID == callerID {
		return httpx.BadRequest("INVALID_TARGET_USER", "cannot start a direct message with yourself")
	}
	return nil
}

// CreateOrGetDM idempotently finds or creates a private 1v1 DM channel between
// the authenticated caller and target_user_id within the workspace.
func (h *Handler) CreateOrGetDM(w http.ResponseWriter, r *http.Request) {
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

	var req createDMRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateDMRequest(principal.UserID, req.TargetUserID, wsRole); err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Verify target is an active non-guest member of this workspace.
	var targetName, targetRole string
	err = h.db.QueryRow(r.Context(), `
		SELECT COALESCE(NULLIF(TRIM(u.name), ''), u.email), wm.role
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
	`, wsID, req.TargetUserID).Scan(&targetName, &targetRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("target user is not an active member of this workspace"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if targetRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "cannot start a direct message with a guest user"))
		return
	}

	slug := dmChannelSlug(principal.UserID, req.TargetUserID)
	callerLabel := strings.TrimSpace(principal.Name)
	if callerLabel == "" {
		callerLabel = principal.Email
	}
	dmName := callerLabel + " / " + targetName
	if len(dmName) > maxChannelNameLen {
		dmName = string([]rune(dmName)[:maxChannelNameLen])
	}

	newID := id.New()
	tag, err := h.db.Exec(r.Context(), `
		INSERT INTO channels (id, workspace_id, project_id, name, slug, description, is_private, created_by)
		VALUES ($1, $2, NULL, $3, $4, '', TRUE, $5)
		ON CONFLICT (workspace_id, slug) DO NOTHING
	`, newID, wsID, dmName, slug, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	created := tag.RowsAffected() > 0

	var ch Channel
	err = h.db.QueryRow(r.Context(), `
		SELECT c.id, c.workspace_id, c.project_id, c.name, c.slug, c.description,
		       c.is_private, c.is_archived, c.created_by,
		       (SELECT COUNT(*) FROM channel_messages m WHERE m.channel_id = c.id),
		       c.created_at, c.updated_at
		FROM channels c
		WHERE c.workspace_id = $1 AND c.slug = $2
	`, wsID, slug).Scan(
		&ch.ID, &ch.WorkspaceID, &ch.ProjectID, &ch.Name, &ch.Slug, &ch.Description,
		&ch.IsPrivate, &ch.IsArchived, &ch.CreatedBy, &ch.MessageCount,
		&ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if created {
		h.broker.Publish(r.Context(), realtime.Event{
			Type:        "channel.created",
			WorkspaceID: wsID,
			EntityID:    &ch.ID,
		})
		httpx.WriteJSON(w, http.StatusCreated, ch)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, ch)
}
