package pageext

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

const maxEmojiRunes = 32

// ReactionSummary groups reactions on a page by emoji.
type ReactionSummary struct {
	Emoji       string      `json:"emoji"`
	Count       int         `json:"count"`
	ReactedByMe bool        `json:"reacted_by_me"`
	UserIDs     []uuid.UUID `json:"user_ids"`
}

type reactionRequest struct {
	Emoji string `json:"emoji"`
}

func validateEmoji(raw string) (string, error) {
	emoji := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(emoji)
	if n == 0 || n > maxEmojiRunes {
		return "", httpx.BadRequest("INVALID_EMOJI", "emoji must be between 1 and 32 characters")
	}
	for _, r := range emoji {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", httpx.BadRequest("INVALID_EMOJI", "emoji must not contain whitespace or control characters")
		}
	}
	return emoji, nil
}

// ListReactions returns grouped emoji reactions for a page.
func (h *Handler) ListReactions(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT emoji, user_id
		FROM page_reactions
		WHERE page_id = $1
		ORDER BY created_at ASC, emoji ASC
	`, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	byEmoji := make(map[string]*ReactionSummary)
	order := make([]string, 0)
	for rows.Next() {
		var emoji string
		var uid uuid.UUID
		if scanErr := rows.Scan(&emoji, &uid); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		summary, ok := byEmoji[emoji]
		if !ok {
			summary = &ReactionSummary{
				Emoji:   emoji,
				UserIDs: make([]uuid.UUID, 0, 1),
			}
			byEmoji[emoji] = summary
			order = append(order, emoji)
		}
		summary.Count++
		summary.UserIDs = append(summary.UserIDs, uid)
		if uid == principal.UserID {
			summary.ReactedByMe = true
		}
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	items := make([]ReactionSummary, 0, len(order))
	for _, emoji := range order {
		items = append(items, *byEmoji[emoji])
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

// AddReaction adds the caller's emoji reaction to a page (idempotent).
func (h *Handler) AddReaction(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, true)
	if err != nil {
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
		INSERT INTO page_reactions (page_id, user_id, emoji)
		VALUES ($1, $2, $3)
		ON CONFLICT (page_id, user_id, emoji) DO NOTHING
	`, pm.id, principal.UserID, emoji); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishEvent(r.Context(), "page.reaction_updated", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"page_id": pm.id,
		"user_id": principal.UserID,
		"emoji":   emoji,
	})
}

// RemoveReaction removes the caller's emoji reaction from a page.
// Accepts emoji via ?emoji=... query parameter or JSON body.
func (h *Handler) RemoveReaction(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawEmoji := r.URL.Query().Get("emoji")
	if strings.TrimSpace(rawEmoji) == "" {
		var req reactionRequest
		if err := decodeOptionalJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		rawEmoji = req.Emoji
	}
	emoji, err := validateEmoji(rawEmoji)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		DELETE FROM page_reactions
		WHERE page_id = $1 AND user_id = $2 AND emoji = $3
	`, pm.id, principal.UserID, emoji); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishEvent(r.Context(), "page.reaction_updated", pm.workspaceID, pm.projectID, &pm.id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"page_id": pm.id,
		"emoji":   emoji,
	})
}
