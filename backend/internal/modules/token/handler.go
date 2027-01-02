package token

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	prefixLen        = 12
	maxNameRunes     = 100
	minExpiresInDays = 1
	maxExpiresInDays = 3650
)

// Handler serves Personal API Token management endpoints (/api/v1/tokens).
type Handler struct {
	db *db.Manager
}

// NewHandler constructs a token module Handler.
func NewHandler(db *db.Manager) *Handler {
	return &Handler{db: db}
}

// TokenItem is the public representation of an API token (never includes token_hash).
type TokenItem struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

type createTokenRequest struct {
	Name          string   `json:"name"`
	ExpiresInDays *int     `json:"expires_in_days"`
	Scopes        []string `json:"scopes"`
}

type createTokenResponse struct {
	Token string    `json:"token"`
	Item  TokenItem `json:"item"`
}

// List returns all API tokens belonging to the authenticated user.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, name, prefix, COALESCE(scopes, ARRAY['*']::text[]), last_used_at, expires_at, created_at
		FROM api_tokens
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]TokenItem, 0)
	for rows.Next() {
		var item TokenItem
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Prefix, &item.Scopes,
			&item.LastUsedAt, &item.ExpiresAt, &item.CreatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if len(item.Scopes) == 0 {
			item.Scopes = []string{auth.ScopeAll}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, items)
}

// Create generates a new Personal API Token for the authenticated user.
// Only the first 12 characters (prefix) and SHA-256 hash are stored; the raw token
// is returned once in the response.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}

	var req createTokenRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, mapTokenDecodeError(err))
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "name is required"))
		return
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "name must be at most 100 characters"))
		return
	}

	scopes, err := auth.NormalizeTokenScopes(req.Scopes)
	if err != nil {
		httpx.WriteError(w, mapTokenScopeError(err))
		return
	}

	var expiresAt *time.Time
	if req.ExpiresInDays != nil {
		days := *req.ExpiresInDays
		if days < minExpiresInDays || days > maxExpiresInDays {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "expires_in_days must be between 1 and 3650"))
			return
		}
		t := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
		expiresAt = &t
	}

	rawToken, tokenHash, err := auth.GenerateOpaqueToken(auth.PATPrefix)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	prefix := rawToken
	if len(prefix) > prefixLen {
		prefix = prefix[:prefixLen]
	}

	var item TokenItem
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO api_tokens (id, user_id, name, prefix, token_hash, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, name, prefix, scopes, last_used_at, expires_at, created_at
	`, id.New(), p.UserID, name, prefix, tokenHash, scopes, expiresAt).Scan(
		&item.ID, &item.Name, &item.Prefix, &item.Scopes,
		&item.LastUsedAt, &item.ExpiresAt, &item.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			httpx.WriteError(w, httpx.Conflict("CONFLICT", "API token conflict, please retry"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryAuth,
		Action:      "token.created",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "created personal API token",
		ActorUserID: &p.UserID,
		ActorEmail:  p.Email,
		ActorName:   p.Name,
		TargetType:  "api_token",
		TargetID:    item.ID.String(),
		TargetLabel: item.Name,
		Details:     map[string]any{"token_prefix": item.Prefix, "scopes": item.Scopes},
	})
	httpx.WriteJSON(w, http.StatusCreated, createTokenResponse{
		Token: rawToken,
		Item:  item,
	})
}

// Delete removes an API token if and only if it is owned by the authenticated user.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}

	tokenID, err := httpx.ParseUUIDParam(r, "tokenId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM api_tokens
		WHERE id = $1 AND user_id = $2
	`, tokenID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("API token not found"))
		return
	}

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelWarn,
		Category:    sysaudit.CategoryAuth,
		Action:      "token.deleted",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "deleted personal API token",
		ActorUserID: &p.UserID,
		ActorEmail:  p.Email,
		ActorName:   p.Name,
		TargetType:  "api_token",
		TargetID:    tokenID.String(),
	})
	w.WriteHeader(http.StatusNoContent)
}
