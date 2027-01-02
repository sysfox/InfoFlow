package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
)

const (
	maxChannelMentionNotify = 100
	maxMentionBodyRunes     = 300
)

func truncateRunes(s string, max int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(collapsed) <= max {
		return collapsed
	}
	r := []rune(collapsed)
	return string(r[:max]) + "..."
}

// diffMentionTokens returns tokens present in curr that were not in prev.
// The special token "all" is reported separately via hasAll.
func diffMentionTokens(curr, prev string) (tokens []string, hasAll bool) {
	currTokens := inbox.ExtractMentionTokens(curr)
	if len(currTokens) == 0 {
		return nil, false
	}
	prevSet := make(map[string]struct{})
	if prev != "" {
		for _, t := range inbox.ExtractMentionTokens(prev) {
			prevSet[t] = struct{}{}
		}
	}
	for _, t := range currTokens {
		if _, existed := prevSet[t]; existed {
			continue
		}
		if t == "all" {
			hasAll = true
			continue
		}
		tokens = append(tokens, t)
	}
	return tokens, hasAll
}

// canBroadcastMentionAll restricts @all notifications to workspace owners/admins.
func canBroadcastMentionAll(wsRole string) bool {
	return auth.IsWorkspaceManager(wsRole)
}

func channelMessageURL(wsID uuid.UUID, projectID *uuid.UUID, channelID uuid.UUID) string {
	if projectID != nil {
		return fmt.Sprintf("/w/%s/projects/%s/channels/%s", wsID, *projectID, channelID)
	}
	return fmt.Sprintf("/w/%s/channels/%s", wsID, channelID)
}

func isUserAllowedInChannel(ch Channel, userID uuid.UUID, wsRole string, pa *auth.ProjectAccess) bool {
	isCreator := ch.CreatedBy != nil && *ch.CreatedBy == userID
	if ch.ProjectID == nil {
		if isDMChannelSlug(ch.Slug) {
			_, ok := computeDMChannelAccess(wsRole, ch.Slug, userID)
			return ok
		}
		_, ok := computeWorkspaceChannelAccess(wsRole, ch.IsPrivate, isCreator)
		return ok
	}
	if pa == nil {
		return false
	}
	_, ok := computeProjectChannelAccess(wsRole, *pa, ch.IsPrivate, isCreator)
	return ok
}

type mentionCandidate struct {
	UserID uuid.UUID
	WSRole string
}

func (h *Handler) notifyChannelMentions(
	ctx context.Context,
	ch Channel,
	msgID uuid.UUID,
	actorID uuid.UUID,
	actorRole string,
	body string,
	prevBody string,
) {
	if h.db == nil {
		return
	}
	tokens, hasAll := diffMentionTokens(body, prevBody)
	if hasAll && !canBroadcastMentionAll(actorRole) {
		hasAll = false
	}
	if !hasAll && len(tokens) == 0 {
		return
	}

	excludeGuests := ch.ProjectID == nil
	var (
		candidates []mentionCandidate
		seen       = make(map[uuid.UUID]struct{})
	)
	if hasAll {
		rows, err := h.db.Query(ctx, `
			SELECT u.id, wm.role
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1
			  AND u.is_active = TRUE
			  AND ($2::boolean = FALSE OR wm.role <> 'guest')
			ORDER BY u.id ASC
			LIMIT $3
		`, ch.WorkspaceID, excludeGuests, maxChannelMentionNotify)
		if err != nil {
			slog.Warn("channel @all mention query failed", "channel_id", ch.ID, "err", err)
			return
		}
		for rows.Next() {
			var c mentionCandidate
			if scanErr := rows.Scan(&c.UserID, &c.WSRole); scanErr != nil {
				rows.Close()
				slog.Warn("channel @all mention scan failed", "channel_id", ch.ID, "err", scanErr)
				return
			}
			if c.UserID == actorID {
				continue
			}
			if _, dup := seen[c.UserID]; dup {
				continue
			}
			seen[c.UserID] = struct{}{}
			candidates = append(candidates, c)
		}
		rowsErr := rows.Err()
		rows.Close()
		if rowsErr != nil {
			slog.Warn("channel @all mention rows failed", "channel_id", ch.ID, "err", rowsErr)
			return
		}
	} else {
		rows, err := h.db.Query(ctx, `
			SELECT u.id, wm.role
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1
			  AND u.is_active = TRUE
			  AND ($3::boolean = FALSE OR wm.role <> 'guest')
			  AND (
				LOWER(u.email) = ANY($2)
				OR LOWER(SPLIT_PART(u.email, '@', 1)) = ANY($2)
				OR LOWER(u.name) = ANY($2)
				OR LOWER(REPLACE(u.name, ' ', '.')) = ANY($2)
				OR LOWER(REPLACE(u.name, ' ', '-')) = ANY($2)
				OR LOWER(REPLACE(u.name, ' ', '_')) = ANY($2)
			  )
			LIMIT $4
		`, ch.WorkspaceID, tokens, excludeGuests, maxChannelMentionNotify)
		if err != nil {
			slog.Warn("channel @mention query failed", "channel_id", ch.ID, "err", err)
			return
		}
		for rows.Next() {
			var c mentionCandidate
			if scanErr := rows.Scan(&c.UserID, &c.WSRole); scanErr != nil {
				rows.Close()
				slog.Warn("channel @mention scan failed", "channel_id", ch.ID, "err", scanErr)
				return
			}
			if c.UserID == actorID {
				continue
			}
			if _, dup := seen[c.UserID]; dup {
				continue
			}
			seen[c.UserID] = struct{}{}
			candidates = append(candidates, c)
		}
		rowsErr := rows.Err()
		rows.Close()
		if rowsErr != nil {
			slog.Warn("channel @mention rows failed", "channel_id", ch.ID, "err", rowsErr)
			return
		}
	}

	if len(candidates) == 0 {
		return
	}

	title := fmt.Sprintf("Mentioned in #%s", ch.Name)
	preview := truncateRunes(body, maxMentionBodyRunes)
	urlStr := channelMessageURL(ch.WorkspaceID, ch.ProjectID, ch.ID)
	payload, _ := json.Marshal(map[string]any{
		"channel_id":   ch.ID,
		"message_id":   msgID,
		"channel_name": ch.Name,
		"mention_all":  hasAll,
	})
	chID := ch.ID
	actor := actorID

	for _, c := range candidates {
		var pa *auth.ProjectAccess
		if ch.ProjectID != nil {
			got, accErr := auth.GetProjectAccess(ctx, h.db, ch.WorkspaceID, *ch.ProjectID, c.UserID)
			if accErr != nil {
				continue
			}
			pa = &got
		}
		if !isUserAllowedInChannel(ch, c.UserID, c.WSRole, pa) {
			continue
		}
		if _, err := inbox.Notify(ctx, h.db, h.broker, inbox.NotifyInput{
			WorkspaceID: ch.WorkspaceID,
			ProjectID:   ch.ProjectID,
			UserID:      c.UserID,
			ActorID:     &actor,
			Kind:        inbox.KindMention,
			EntityType:  inbox.EntityChannel,
			EntityID:    &chID,
			Title:       title,
			Body:        preview,
			URL:         urlStr,
			Payload:     payload,
		}); err != nil {
			slog.Warn("channel @mention notify failed", "channel_id", ch.ID, "user_id", c.UserID, "err", err)
		}
	}
}
