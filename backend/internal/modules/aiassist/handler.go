package aiassist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const (
	maxInputChars           = 32000
	maxModelLen             = 200
	maxActionItems          = 20
	maxProjectDays          = 30
	maxRateLimitEntries     = 4096
	assistUserLimitPerMin   = 20
	assistWorkspaceLimitMin = 60
)

type rateWindow struct {
	count   int
	resetAt time.Time
}

// fixedWindowLimiter is a bounded in-memory rate limiter (Redis-absent safe).
type fixedWindowLimiter struct {
	mu      sync.Mutex
	maxKeys int
	entries map[string]rateWindow
}

func newFixedWindowLimiter(maxKeys int) *fixedWindowLimiter {
	if maxKeys <= 0 {
		maxKeys = maxRateLimitEntries
	}
	return &fixedWindowLimiter{
		maxKeys: maxKeys,
		entries: make(map[string]rateWindow),
	}
}

func (l *fixedWindowLimiter) allow(key string, limit int, window time.Duration, now time.Time) bool {
	if limit <= 0 || window <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cur, ok := l.entries[key]
	if !ok || !now.Before(cur.resetAt) {
		if !ok && len(l.entries) >= l.maxKeys {
			for k, v := range l.entries {
				if !now.Before(v.resetAt) {
					delete(l.entries, k)
				}
			}
			if len(l.entries) >= l.maxKeys {
				for k := range l.entries {
					delete(l.entries, k)
					break
				}
			}
		}
		l.entries[key] = rateWindow{count: 1, resetAt: now.Add(window)}
		return true
	}
	if cur.count >= limit {
		return false
	}
	cur.count++
	l.entries[key] = cur
	return true
}

var validProviders = map[string]bool{
	"openai_compatible": true,
	"openai":            true,
	"anthropic":         true,
	"ollama":            true,
	"custom":            true,
}

// Options configures the aiassist Handler.
type Options struct {
	// SigningSecret is required to encrypt/decrypt ai_settings.api_key_enc via AES-256-GCM.
	SigningSecret string
	// AllowLocalOllama permits loopback URLs (127.0.0.1/::1/localhost) strictly when provider == "ollama".
	AllowLocalOllama bool
}

// Handler serves singleton AI settings (system admin only) and optional collaboration assist endpoints.
type Handler struct {
	db               *db.Manager
	broker           *realtime.Broker
	signingSecret    string
	allowLocalOllama bool
	limiter          *fixedWindowLimiter
	limiterOnce      sync.Once
}

// NewHandler creates a new aiassist Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker, opts Options) *Handler {
	return &Handler{
		db:               db,
		broker:           broker,
		signingSecret:    opts.SigningSecret,
		allowLocalOllama: opts.AllowLocalOllama,
		limiter:          newFixedWindowLimiter(maxRateLimitEntries),
	}
}

func (h *Handler) rateLimiter() *fixedWindowLimiter {
	h.limiterOnce.Do(func() {
		if h.limiter == nil {
			h.limiter = newFixedWindowLimiter(maxRateLimitEntries)
		}
	})
	return h.limiter
}

func (h *Handler) checkAssistRateLimit(w http.ResponseWriter, wsID, userID uuid.UUID) bool {
	lim := h.rateLimiter()
	now := time.Now().UTC()
	userKey := "u:" + wsID.String() + ":" + userID.String()
	if !lim.allow(userKey, assistUserLimitPerMin, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		httpx.WriteError(w, httpx.TooManyRequests("ai assistant rate limit exceeded, please retry shortly"))
		return false
	}
	wsKey := "w:" + wsID.String()
	if !lim.allow(wsKey, assistWorkspaceLimitMin, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		httpx.WriteError(w, httpx.TooManyRequests("workspace ai assistant rate limit exceeded, please retry shortly"))
		return false
	}
	return true
}

// RegisterRoutes mounts workspace AI assist routes and admin AI settings routes.
//
// IMPORTANT router wiring note:
// Mount admin mutating routes (PATCH /admin/ai-settings, POST /admin/ai-settings/test)
// behind auth.RequireSessionOnly and auth.RequireSystemOwner(pool).
// Handlers also verify auth.IsInstanceOwner (users.is_system_admin) as defense-in-depth.
func (h *Handler) RegisterRoutes(r chi.Router) {
	// Workspace assistant endpoints (safe status + optional assist actions)
	r.Get("/workspaces/{wsId}/ai/status", h.Status)
	r.Post("/workspaces/{wsId}/ai/summarize-page", h.SummarizePage)
	r.Post("/workspaces/{wsId}/ai/extract-actions", h.ExtractActions)
	r.Post("/workspaces/{wsId}/ai/draft-update", h.DraftUpdate)

	// Instance-level admin configuration (users.is_system_admin required; wire behind RequireSessionOnly)
	r.Get("/admin/ai-settings", h.GetSettings)
	r.Patch("/admin/ai-settings", h.UpdateSettings)
	r.Post("/admin/ai-settings/test", h.TestConnection)
}

type settingsRow struct {
	Enabled             bool
	Provider            string
	BaseURL             string
	Model               string
	APIKeyEnc           string
	Temperature         float64
	MaxTokens           int
	TimeoutSec          int
	AllowIssueAssist    bool
	AllowPageAssist     bool
	AllowTriageAssist   bool
	AllowStandupSummary bool
	UpdatedBy           *uuid.UUID
	UpdatedAt           time.Time
}

type resolvedConfig struct {
	Provider    string
	BaseURL     string
	Model       string
	APIKey      string
	Temperature float64
	MaxTokens   int
	TimeoutSec  int
}

// AISettingsView is the masked admin representation (never exposes plaintext or encrypted API key).
type AISettingsView struct {
	Enabled             bool       `json:"enabled"`
	Provider            string     `json:"provider"`
	BaseURL             string     `json:"base_url"`
	Model               string     `json:"model"`
	HasAPIKey           bool       `json:"has_api_key"`
	APIKeyHint          string     `json:"api_key_hint"`
	Temperature         float64    `json:"temperature"`
	MaxTokens           int        `json:"max_tokens"`
	TimeoutSec          int        `json:"timeout_sec"`
	AllowIssueAssist    bool       `json:"allow_issue_assist"`
	AllowPageAssist     bool       `json:"allow_page_assist"`
	AllowTriageAssist   bool       `json:"allow_triage_assist"`
	AllowStandupSummary bool       `json:"allow_standup_summary"`
	UpdatedBy           *uuid.UUID `json:"updated_by"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// AIStatusView is the safe workspace-facing capability summary.
type AIStatusView struct {
	Enabled             bool `json:"enabled"`
	Configured          bool `json:"configured"`
	AllowIssueAssist    bool `json:"allow_issue_assist"`
	AllowPageAssist     bool `json:"allow_page_assist"`
	AllowTriageAssist   bool `json:"allow_triage_assist"`
	AllowStandupSummary bool `json:"allow_standup_summary"`
}

type updateSettingsRequest struct {
	Enabled             *bool    `json:"enabled"`
	Provider            *string  `json:"provider"`
	BaseURL             *string  `json:"base_url"`
	Model               *string  `json:"model"`
	APIKey              *string  `json:"api_key"`
	ClearAPIKey         bool     `json:"clear_api_key"`
	Temperature         *float64 `json:"temperature"`
	MaxTokens           *int     `json:"max_tokens"`
	TimeoutSec          *int     `json:"timeout_sec"`
	AllowIssueAssist    *bool    `json:"allow_issue_assist"`
	AllowPageAssist     *bool    `json:"allow_page_assist"`
	AllowTriageAssist   *bool    `json:"allow_triage_assist"`
	AllowStandupSummary *bool    `json:"allow_standup_summary"`
}

type summarizePageRequest struct {
	PageID  *uuid.UUID `json:"page_id"`
	Title   string     `json:"title"`
	Content string     `json:"content"`
}

type summarizePageResponse struct {
	Summary   string   `json:"summary"`
	KeyPoints []string `json:"key_points"`
}

type extractActionsRequest struct {
	Text      string     `json:"text"`
	ProjectID *uuid.UUID `json:"project_id"`
	IssueID   *uuid.UUID `json:"issue_id"`
}

type ActionCandidate struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Priority    string `json:"priority"`
}

type extractActionsResponse struct {
	Items []ActionCandidate `json:"items"`
}

type draftUpdateRequest struct {
	ProjectID uuid.UUID `json:"project_id"`
	Days      int       `json:"days"`
	Kind      string    `json:"kind"` // project_update | standup
}

type draftUpdateResponse struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Health string `json:"health"`
}

func (h *Handler) requireSystemAdmin(r *http.Request) (auth.Principal, error) {
	principal := auth.MustPrincipal(r.Context())
	isAdmin, err := auth.IsInstanceOwner(r.Context(), h.db, principal.UserID)
	if err != nil {
		return principal, err
	}
	if !isAdmin {
		return principal, httpx.Forbidden("ADMIN_REQUIRED", "system admin privileges are required")
	}
	return principal, nil
}

func (h *Handler) loadSettings(ctx context.Context) (settingsRow, error) {
	var row settingsRow
	err := h.db.QueryRow(ctx, `
		SELECT enabled, provider, base_url, model, api_key_enc,
		       temperature, max_tokens, timeout_sec,
		       allow_issue_assist, allow_page_assist, allow_triage_assist, allow_standup_summary,
		       updated_by, updated_at
		FROM ai_settings
		WHERE id = 1
	`).Scan(
		&row.Enabled, &row.Provider, &row.BaseURL, &row.Model, &row.APIKeyEnc,
		&row.Temperature, &row.MaxTokens, &row.TimeoutSec,
		&row.AllowIssueAssist, &row.AllowPageAssist, &row.AllowTriageAssist, &row.AllowStandupSummary,
		&row.UpdatedBy, &row.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return settingsRow{
			Provider:            "openai_compatible",
			Temperature:         0.3,
			MaxTokens:           2048,
			TimeoutSec:          30,
			AllowIssueAssist:    true,
			AllowPageAssist:     true,
			AllowTriageAssist:   true,
			AllowStandupSummary: true,
		}, nil
	}
	return row, err
}

func (h *Handler) toView(row settingsRow) AISettingsView {
	hint := ""
	if row.APIKeyEnc != "" {
		if plain, err := decryptAPIKey(h.signingSecret, row.APIKeyEnc); err == nil {
			hint = maskAPIKey(plain)
		} else {
			hint = "****"
		}
	}
	return AISettingsView{
		Enabled:             row.Enabled,
		Provider:            row.Provider,
		BaseURL:             row.BaseURL,
		Model:               row.Model,
		HasAPIKey:           row.APIKeyEnc != "",
		APIKeyHint:          hint,
		Temperature:         row.Temperature,
		MaxTokens:           row.MaxTokens,
		TimeoutSec:          row.TimeoutSec,
		AllowIssueAssist:    row.AllowIssueAssist,
		AllowPageAssist:     row.AllowPageAssist,
		AllowTriageAssist:   row.AllowTriageAssist,
		AllowStandupSummary: row.AllowStandupSummary,
		UpdatedBy:           row.UpdatedBy,
		UpdatedAt:           row.UpdatedAt,
	}
}

func (h *Handler) resolveActiveConfig(ctx context.Context, feature string) (resolvedConfig, error) {
	row, err := h.loadSettings(ctx)
	if err != nil {
		return resolvedConfig{}, err
	}
	if !row.Enabled || strings.TrimSpace(row.BaseURL) == "" || strings.TrimSpace(row.Model) == "" {
		return resolvedConfig{}, httpx.NewError(http.StatusServiceUnavailable, "AI_DISABLED", "ai assistant is disabled or not configured")
	}
	switch feature {
	case "page":
		if !row.AllowPageAssist {
			return resolvedConfig{}, httpx.NewError(http.StatusServiceUnavailable, "AI_FEATURE_DISABLED", "page AI assist is disabled")
		}
	case "issue":
		if !row.AllowIssueAssist {
			return resolvedConfig{}, httpx.NewError(http.StatusServiceUnavailable, "AI_FEATURE_DISABLED", "issue AI assist is disabled")
		}
	case "standup":
		if !row.AllowStandupSummary {
			return resolvedConfig{}, httpx.NewError(http.StatusServiceUnavailable, "AI_FEATURE_DISABLED", "standup/update AI summary is disabled")
		}
	}
	var apiKey string
	if row.APIKeyEnc != "" {
		apiKey, err = decryptAPIKey(h.signingSecret, row.APIKeyEnc)
		if err != nil {
			return resolvedConfig{}, httpx.NewError(http.StatusServiceUnavailable, "AI_KEY_ERROR", "unable to decrypt configured AI API key")
		}
	}
	return resolvedConfig{
		Provider:    row.Provider,
		BaseURL:     row.BaseURL,
		Model:       row.Model,
		APIKey:      apiKey,
		Temperature: row.Temperature,
		MaxTokens:   row.MaxTokens,
		TimeoutSec:  row.TimeoutSec,
	}, nil
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func stripJSONFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
	}
	return strings.TrimSpace(trimmed)
}

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireSystemAdmin(r); err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := h.loadSettings(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.toView(row))
}

func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	principal, err := h.requireSystemAdmin(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateSettingsRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	cur, err := h.loadSettings(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.Provider != nil {
		p := strings.TrimSpace(*req.Provider)
		if !validProviders[p] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROVIDER", "unsupported AI provider"))
			return
		}
		cur.Provider = p
	}
	allowLoopback := h.allowLocalOllama && cur.Provider == "ollama"
	if req.BaseURL != nil {
		norm, vErr := validateBaseURL(*req.BaseURL, allowLoopback)
		if vErr != nil {
			httpx.WriteError(w, vErr)
			return
		}
		cur.BaseURL = norm
	} else if req.Provider != nil && strings.TrimSpace(cur.BaseURL) != "" {
		norm, vErr := validateBaseURL(cur.BaseURL, allowLoopback)
		if vErr != nil {
			httpx.WriteError(w, vErr)
			return
		}
		cur.BaseURL = norm
	}
	if req.Model != nil {
		m := strings.TrimSpace(*req.Model)
		if utf8.RuneCountInString(m) > maxModelLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MODEL", "model name too long"))
			return
		}
		cur.Model = m
	}
	if req.ClearAPIKey {
		cur.APIKeyEnc = ""
	} else if req.APIKey != nil {
		rawKey := strings.TrimSpace(*req.APIKey)
		if rawKey != "" {
			enc, eErr := encryptAPIKey(h.signingSecret, rawKey)
			if eErr != nil {
				httpx.WriteError(w, httpx.ServiceUnavailable("ai api key encryption signing secret is not configured"))
				return
			}
			cur.APIKeyEnc = enc
		}
	}
	if req.Temperature != nil {
		if *req.Temperature < 0 || *req.Temperature > 2 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TEMPERATURE", "temperature must be between 0 and 2"))
			return
		}
		cur.Temperature = *req.Temperature
	}
	if req.MaxTokens != nil {
		if *req.MaxTokens < 64 || *req.MaxTokens > 32768 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MAX_TOKENS", "max_tokens must be between 64 and 32768"))
			return
		}
		cur.MaxTokens = *req.MaxTokens
	}
	if req.TimeoutSec != nil {
		if *req.TimeoutSec < 5 || *req.TimeoutSec > 180 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TIMEOUT", "timeout_sec must be between 5 and 180"))
			return
		}
		cur.TimeoutSec = *req.TimeoutSec
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.AllowIssueAssist != nil {
		cur.AllowIssueAssist = *req.AllowIssueAssist
	}
	if req.AllowPageAssist != nil {
		cur.AllowPageAssist = *req.AllowPageAssist
	}
	if req.AllowTriageAssist != nil {
		cur.AllowTriageAssist = *req.AllowTriageAssist
	}
	if req.AllowStandupSummary != nil {
		cur.AllowStandupSummary = *req.AllowStandupSummary
	}

	var updated settingsRow
	err = h.db.QueryRow(ctx, `
		INSERT INTO ai_settings (
			id, enabled, provider, base_url, model, api_key_enc,
			temperature, max_tokens, timeout_sec,
			allow_issue_assist, allow_page_assist, allow_triage_assist, allow_standup_summary,
			updated_by, updated_at
		) VALUES (
			1, $1, $2, $3, $4, $5,
			$6, $7, $8,
			$9, $10, $11, $12,
			$13, NOW()
		)
		ON CONFLICT (id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			provider = EXCLUDED.provider,
			base_url = EXCLUDED.base_url,
			model = EXCLUDED.model,
			api_key_enc = EXCLUDED.api_key_enc,
			temperature = EXCLUDED.temperature,
			max_tokens = EXCLUDED.max_tokens,
			timeout_sec = EXCLUDED.timeout_sec,
			allow_issue_assist = EXCLUDED.allow_issue_assist,
			allow_page_assist = EXCLUDED.allow_page_assist,
			allow_triage_assist = EXCLUDED.allow_triage_assist,
			allow_standup_summary = EXCLUDED.allow_standup_summary,
			updated_by = EXCLUDED.updated_by,
			updated_at = NOW()
		RETURNING enabled, provider, base_url, model, api_key_enc,
		          temperature, max_tokens, timeout_sec,
		          allow_issue_assist, allow_page_assist, allow_triage_assist, allow_standup_summary,
		          updated_by, updated_at
	`, cur.Enabled, cur.Provider, cur.BaseURL, cur.Model, cur.APIKeyEnc,
		cur.Temperature, cur.MaxTokens, cur.TimeoutSec,
		cur.AllowIssueAssist, cur.AllowPageAssist, cur.AllowTriageAssist, cur.AllowStandupSummary,
		principal.UserID).Scan(
		&updated.Enabled, &updated.Provider, &updated.BaseURL, &updated.Model, &updated.APIKeyEnc,
		&updated.Temperature, &updated.MaxTokens, &updated.TimeoutSec,
		&updated.AllowIssueAssist, &updated.AllowPageAssist, &updated.AllowTriageAssist, &updated.AllowStandupSummary,
		&updated.UpdatedBy, &updated.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.toView(updated))
}

func (h *Handler) TestConnection(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireSystemAdmin(r); err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := h.loadSettings(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if strings.TrimSpace(row.BaseURL) == "" || strings.TrimSpace(row.Model) == "" {
		httpx.WriteError(w, httpx.BadRequest("AI_NOT_CONFIGURED", "base_url and model must be configured before testing"))
		return
	}
	var apiKey string
	if row.APIKeyEnc != "" {
		apiKey, err = decryptAPIKey(h.signingSecret, row.APIKeyEnc)
		if err != nil {
			httpx.WriteError(w, httpx.ServiceUnavailable("unable to decrypt configured AI API key"))
			return
		}
	}
	cfg := resolvedConfig{
		Provider:    row.Provider,
		BaseURL:     row.BaseURL,
		Model:       row.Model,
		APIKey:      apiKey,
		Temperature: 0,
		MaxTokens:   64,
		TimeoutSec:  min(row.TimeoutSec, 30),
	}
	start := time.Now()
	_, callErr := callChatCompletion(r.Context(), cfg, "Reply with OK.", "ping", h.allowLocalOllama)
	latency := time.Since(start).Milliseconds()
	if callErr != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latency,
			"model":      row.Model,
			"error":      callErr.Error(),
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"model":      row.Model,
	})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	if _, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	row, err := h.loadSettings(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	configured := strings.TrimSpace(row.BaseURL) != "" && strings.TrimSpace(row.Model) != ""
	httpx.WriteJSON(w, http.StatusOK, AIStatusView{
		Enabled:             row.Enabled && configured,
		Configured:          configured,
		AllowIssueAssist:    row.AllowIssueAssist,
		AllowPageAssist:     row.AllowPageAssist,
		AllowTriageAssist:   row.AllowTriageAssist,
		AllowStandupSummary: row.AllowStandupSummary,
	})
}

func (h *Handler) SummarizePage(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot invoke AI assist"))
		return
	}
	if !h.checkAssistRateLimit(w, wsID, principal.UserID) {
		return
	}

	ctx := r.Context()
	cfg, err := h.resolveActiveConfig(ctx, "page")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req summarizePageRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	title := strings.TrimSpace(req.Title)
	content := strings.TrimSpace(req.Content)
	if req.PageID != nil && *req.PageID != uuid.Nil {
		var pageProjID *uuid.UUID
		err := h.db.QueryRow(ctx, `
			SELECT project_id, title, content FROM pages WHERE id = $1 AND workspace_id = $2
		`, *req.PageID, wsID).Scan(&pageProjID, &title, &content)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if pageProjID != nil {
			pAccess, pErr := auth.GetProjectAccess(ctx, h.db, wsID, *pageProjID, principal.UserID)
			if pErr != nil || !pAccess.CanRead {
				httpx.WriteError(w, httpx.NotFound("page not found"))
				return
			}
		}
	}
	if content == "" && title == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_INPUT", "page_id or content is required"))
		return
	}

	prompt := fmt.Sprintf("Title: %s\n\nContent:\n%s", truncateRunes(title, 300), truncateRunes(content, maxInputChars))
	raw, err := callChatCompletion(
		ctx,
		cfg,
		`You summarize technical wiki pages concisely. Return ONLY valid JSON with shape {"summary":"...","key_points":["..."]}. Use the same language as the input.`,
		prompt,
		h.allowLocalOllama,
	)
	if err != nil {
		httpx.WriteError(w, httpx.ServiceUnavailable(publicProviderErrorMessage(err)))
		return
	}

	var resp summarizePageResponse
	if err := json.Unmarshal([]byte(stripJSONFence(raw)), &resp); err != nil || strings.TrimSpace(resp.Summary) == "" {
		resp = summarizePageResponse{
			Summary:   raw,
			KeyPoints: []string{},
		}
	}
	if resp.KeyPoints == nil {
		resp.KeyPoints = []string{}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) ExtractActions(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot invoke AI assist"))
		return
	}
	if !h.checkAssistRateLimit(w, wsID, principal.UserID) {
		return
	}

	ctx := r.Context()
	cfg, err := h.resolveActiveConfig(ctx, "issue")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req extractActionsRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	text := strings.TrimSpace(req.Text)
	if req.ProjectID != nil && req.IssueID != nil && *req.ProjectID != uuid.Nil && *req.IssueID != uuid.Nil {
		pAccess, pErr := auth.GetProjectAccess(ctx, h.db, wsID, *req.ProjectID, principal.UserID)
		if pErr != nil || !pAccess.CanRead {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		var title, desc string
		err := h.db.QueryRow(ctx, `
			SELECT title, description FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		`, *req.IssueID, *req.ProjectID, wsID).Scan(&title, &desc)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Issue: %s\n%s\n\nComments:\n", title, desc)
		rows, qErr := h.db.Query(ctx, `
			SELECT body FROM issue_comments WHERE issue_id = $1 ORDER BY created_at ASC LIMIT 50
		`, *req.IssueID)
		if qErr != nil {
			httpx.WriteError(w, qErr)
			return
		}
		for rows.Next() {
			var body string
			if sErr := rows.Scan(&body); sErr != nil {
				rows.Close()
				httpx.WriteError(w, sErr)
				return
			}
			fmt.Fprintf(&b, "- %s\n", body)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			httpx.WriteError(w, err)
			return
		}
		text = b.String()
	}
	if text == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_INPUT", "text or project_id+issue_id is required"))
		return
	}

	raw, err := callChatCompletion(
		ctx,
		cfg,
		`Extract actionable follow-up tasks from the input. Return ONLY valid JSON with shape {"items":[{"title":"...","description":"...","priority":"urgent|high|medium|low|none"}]}. Max 20 items. Use the same language as the input.`,
		truncateRunes(text, maxInputChars),
		h.allowLocalOllama,
	)
	if err != nil {
		httpx.WriteError(w, httpx.ServiceUnavailable(publicProviderErrorMessage(err)))
		return
	}

	var resp extractActionsResponse
	if err := json.Unmarshal([]byte(stripJSONFence(raw)), &resp); err != nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("ai provider returned malformed action items JSON"))
		return
	}
	if len(resp.Items) > maxActionItems {
		resp.Items = resp.Items[:maxActionItems]
	}
	validPrio := map[string]bool{"urgent": true, "high": true, "medium": true, "low": true, "none": true}
	clean := make([]ActionCandidate, 0, len(resp.Items))
	for _, it := range resp.Items {
		t := strings.TrimSpace(it.Title)
		if t == "" {
			continue
		}
		p := strings.ToLower(strings.TrimSpace(it.Priority))
		if !validPrio[p] {
			p = "none"
		}
		clean = append(clean, ActionCandidate{
			Title:       truncateRunes(t, 300),
			Description: strings.TrimSpace(it.Description),
			Priority:    p,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, extractActionsResponse{Items: clean})
}

func (h *Handler) DraftUpdate(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot invoke AI assist"))
		return
	}
	if !h.checkAssistRateLimit(w, wsID, principal.UserID) {
		return
	}

	ctx := r.Context()
	cfg, err := h.resolveActiveConfig(ctx, "standup")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req draftUpdateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.ProjectID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT", "project_id is required"))
		return
	}
	pAccess, err := auth.GetProjectAccess(ctx, h.db, wsID, req.ProjectID, principal.UserID)
	if err != nil || !pAccess.CanRead {
		httpx.WriteError(w, httpx.NotFound("project not found"))
		return
	}
	days := req.Days
	if days <= 0 {
		days = 7
	}
	if days > maxProjectDays {
		days = maxProjectDays
	}
	kind := strings.TrimSpace(req.Kind)
	if kind != "standup" {
		kind = "project_update"
	}

	since := time.Now().UTC().AddDate(0, 0, -days)
	var projName string
	if err := h.db.QueryRow(ctx, `SELECT name FROM projects WHERE id = $1 AND workspace_id = $2`, req.ProjectID, wsID).Scan(&projName); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT i.identifier, i.title, i.priority, s.state_group
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1 AND i.project_id = $2 AND i.updated_at >= $3
		ORDER BY i.updated_at DESC
		LIMIT 60
	`, wsID, req.ProjectID, since)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s (past %d days, format: %s)\nRecent issues:\n", projName, days, kind)
	count := 0
	for rows.Next() {
		var ident, title, prio, sg string
		if sErr := rows.Scan(&ident, &title, &prio, &sg); sErr != nil {
			rows.Close()
			httpx.WriteError(w, sErr)
			return
		}
		fmt.Fprintf(&b, "- [%s] %s (%s, %s)\n", sg, ident+": "+title, prio, sg)
		count++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if count == 0 {
		b.WriteString("(no recently updated issues)\n")
	}

	raw, err := callChatCompletion(
		ctx,
		cfg,
		`Draft a concise project status update or standup summary in Markdown based on the provided recent issue activity. Return ONLY valid JSON with shape {"title":"...","body":"...","health":"on_track|at_risk|off_track"}.`,
		truncateRunes(b.String(), maxInputChars),
		h.allowLocalOllama,
	)
	if err != nil {
		httpx.WriteError(w, httpx.ServiceUnavailable(publicProviderErrorMessage(err)))
		return
	}

	var resp draftUpdateResponse
	if err := json.Unmarshal([]byte(stripJSONFence(raw)), &resp); err != nil || strings.TrimSpace(resp.Body) == "" {
		resp = draftUpdateResponse{
			Title:  fmt.Sprintf("%s update (%dd)", projName, days),
			Body:   raw,
			Health: "on_track",
		}
	}
	if resp.Health != "on_track" && resp.Health != "at_risk" && resp.Health != "off_track" {
		resp.Health = "on_track"
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}
