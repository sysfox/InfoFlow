package gitlink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/automation"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/jackc/pgx/v5"
)

const (
	maxWebhookBodyBytes       = 5 << 20 // 5 MiB
	maxIssueLinkMetadataBytes = 16 << 10 // 16 KiB
	maxWebhookRateEntries     = 4096
	webhookIPLimitPerMin      = 60
	webhookTokenLimitPerMin   = 30
)

type webhookRateWindow struct {
	count   int
	resetAt time.Time
}

type webhookRateLimiter struct {
	mu      sync.Mutex
	maxKeys int
	entries map[string]webhookRateWindow
}

func newWebhookRateLimiter(maxKeys int) *webhookRateLimiter {
	if maxKeys <= 0 {
		maxKeys = maxWebhookRateEntries
	}
	return &webhookRateLimiter{
		maxKeys: maxKeys,
		entries: make(map[string]webhookRateWindow),
	}
}

func (l *webhookRateLimiter) allow(key string, limit int, window time.Duration, now time.Time) bool {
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
		l.entries[key] = webhookRateWindow{count: 1, resetAt: now.Add(window)}
		return true
	}
	if cur.count >= limit {
		return false
	}
	cur.count++
	l.entries[key] = cur
	return true
}

type webhookIntegrationRecord struct {
	id                    uuid.UUID
	wsID                  uuid.UUID
	projID                uuid.UUID
	provider              string
	secretEnc             string
	isEnabled             bool
	autoLink              bool
	autoTransitionStateID *uuid.UUID
}

var (
	validProviders = map[string]bool{
		"github":  true,
		"gitlab":  true,
		"gitea":   true,
		"generic": true,
	}
	validLinkKinds = map[string]bool{
		"commit": true,
		"branch": true,
		"pr":     true,
		"mr":     true,
	}
)

type Handler struct {
	db             *db.Manager
	broker         *realtime.Broker
	redis          *redisx.Client
	signingSecret  string
	publicURL      string
	webhookLimiter *webhookRateLimiter
	limiterOnce    sync.Once
	lookupWebhook  func(ctx context.Context, tokenHash string) (webhookIntegrationRecord, error)
}

func (h *Handler) WithRedis(rdb *redisx.Client) *Handler {
	h.redis = rdb
	return h
}

func NewHandler(db *db.Manager, broker *realtime.Broker, signingSecret, publicURL string) *Handler {
	return &Handler{
		db:             db,
		broker:         broker,
		signingSecret:  signingSecret,
		publicURL:      strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		webhookLimiter: newWebhookRateLimiter(maxWebhookRateEntries),
	}
}

func (h *Handler) rateLimiter() *webhookRateLimiter {
	h.limiterOnce.Do(func() {
		if h.webhookLimiter == nil {
			h.webhookLimiter = newWebhookRateLimiter(maxWebhookRateEntries)
		}
	})
	return h.webhookLimiter
}

func (h *Handler) lookupIntegrationByTokenHash(ctx context.Context, tokenHash string) (webhookIntegrationRecord, error) {
	if h.lookupWebhook != nil {
		return h.lookupWebhook(ctx, tokenHash)
	}
	var rec webhookIntegrationRecord
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, provider, webhook_secret_enc, is_enabled, auto_link_issues, auto_transition_state_id
		FROM git_integrations
		WHERE webhook_token_hash = $1
	`, tokenHash).Scan(&rec.id, &rec.wsID, &rec.projID, &rec.provider, &rec.secretEnc, &rec.isEnabled, &rec.autoLink, &rec.autoTransitionStateID)
	return rec, err
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/git-integrations", h.ListIntegrations)
	r.Post("/workspaces/{wsId}/projects/{projId}/git-integrations", h.CreateIntegration)
	r.Patch("/workspaces/{wsId}/projects/{projId}/git-integrations/{integrationId}", h.UpdateIntegration)
	r.Delete("/workspaces/{wsId}/projects/{projId}/git-integrations/{integrationId}", h.DeleteIntegration)

	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/git-links", h.ListIssueLinks)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/git-links", h.CreateIssueLink)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/git-links/{linkId}", h.DeleteIssueLink)
}

func (h *Handler) RegisterPublicRoutes(r chi.Router) {
	r.Post("/webhooks/git/{token}", h.HandleWebhook)
}

func sanitizeExternalURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if u.Host == "" {
		return ""
	}
	return u.String()
}

func (h *Handler) ensureStateInProject(ctx context.Context, projID uuid.UUID, stateID *uuid.UUID) error {
	if stateID == nil {
		return nil
	}
	var exists bool
	if err := h.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)
	`, *stateID, projID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.BadRequest("INVALID_STATE", "auto_transition_state_id does not belong to this project")
	}
	return nil
}

func (h *Handler) buildWebhookURL(token string) string {
	rel := "/api/v1/webhooks/git/" + token
	if h.publicURL != "" {
		return h.publicURL + rel
	}
	return rel
}

func (h *Handler) ListIntegrations(w http.ResponseWriter, r *http.Request) {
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
		SELECT id, workspace_id, project_id, provider, repo_full_name, (webhook_secret_enc <> ''),
		       is_enabled, auto_link_issues, auto_transition_state_id, created_by, created_at, updated_at
		FROM git_integrations
		WHERE workspace_id = $1 AND project_id = $2
		ORDER BY created_at DESC
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Integration, 0)
	for rows.Next() {
		var gi Integration
		if scanErr := rows.Scan(
			&gi.ID, &gi.WorkspaceID, &gi.ProjectID, &gi.Provider, &gi.RepoFullName, &gi.HasWebhookSecret,
			&gi.IsEnabled, &gi.AutoLinkIssues, &gi.AutoTransitionStateID, &gi.CreatedBy, &gi.CreatedAt, &gi.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, gi)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createIntegrationRequest struct {
	Provider              string     `json:"provider"`
	RepoFullName          string     `json:"repo_full_name"`
	IsEnabled             *bool      `json:"is_enabled"`
	AutoLinkIssues        *bool      `json:"auto_link_issues"`
	AutoTransitionStateID *uuid.UUID `json:"auto_transition_state_id"`
}

func (h *Handler) CreateIntegration(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to manage git integrations"))
		return
	}

	var req createIntegrationRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if !validProviders[provider] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PROVIDER", "provider must be one of github, gitlab, gitea, generic"))
		return
	}
	repo := strings.TrimSpace(req.RepoFullName)
	if repo == "" || utf8.RuneCountInString(repo) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_REPO", "repo_full_name must be between 1 and 200 characters"))
		return
	}
	if err := h.ensureStateInProject(r.Context(), projID, req.AutoTransitionStateID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	token, err := generateToken()
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	secret, err := generateSecret()
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	secretEnc, err := encryptSecret(h.signingSecret, secret)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("failed to encrypt webhook secret: "+err.Error()))
		return
	}

	isEnabled := true
	if req.IsEnabled != nil {
		isEnabled = *req.IsEnabled
	}
	autoLink := true
	if req.AutoLinkIssues != nil {
		autoLink = *req.AutoLinkIssues
	}

	intID := id.New()
	var gi Integration
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO git_integrations (
			id, workspace_id, project_id, provider, repo_full_name,
			webhook_secret_enc, webhook_token_hash, is_enabled, auto_link_issues,
			auto_transition_state_id, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING id, workspace_id, project_id, provider, repo_full_name, (webhook_secret_enc <> ''),
		          is_enabled, auto_link_issues, auto_transition_state_id, created_by, created_at, updated_at
	`, intID, wsID, projID, provider, repo, secretEnc, hashToken(token), isEnabled, autoLink, req.AutoTransitionStateID, principal.UserID).Scan(
		&gi.ID, &gi.WorkspaceID, &gi.ProjectID, &gi.Provider, &gi.RepoFullName, &gi.HasWebhookSecret,
		&gi.IsEnabled, &gi.AutoLinkIssues, &gi.AutoTransitionStateID, &gi.CreatedBy, &gi.CreatedAt, &gi.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, CreatedIntegration{
		Integration:   gi,
		WebhookURL:    h.buildWebhookURL(token),
		WebhookSecret: secret,
	})
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		o.value = nil
		return nil
	}
	u, err := id.Parse(s)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

type updateIntegrationRequest struct {
	RepoFullName          *string      `json:"repo_full_name"`
	IsEnabled             *bool        `json:"is_enabled"`
	AutoLinkIssues        *bool        `json:"auto_link_issues"`
	AutoTransitionStateID optionalUUID `json:"auto_transition_state_id"`
}

func (h *Handler) UpdateIntegration(w http.ResponseWriter, r *http.Request) {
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
	intID, err := httpx.ParseUUIDParam(r, "integrationId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to update git integrations"))
		return
	}

	var gi Integration
	err = h.db.QueryRow(r.Context(), `
		SELECT id, workspace_id, project_id, provider, repo_full_name, (webhook_secret_enc <> ''),
		       is_enabled, auto_link_issues, auto_transition_state_id, created_by, created_at, updated_at
		FROM git_integrations
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intID, projID, wsID).Scan(
		&gi.ID, &gi.WorkspaceID, &gi.ProjectID, &gi.Provider, &gi.RepoFullName, &gi.HasWebhookSecret,
		&gi.IsEnabled, &gi.AutoLinkIssues, &gi.AutoTransitionStateID, &gi.CreatedBy, &gi.CreatedAt, &gi.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("git integration not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var req updateIntegrationRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.RepoFullName != nil {
		repo := strings.TrimSpace(*req.RepoFullName)
		if repo == "" || utf8.RuneCountInString(repo) > 200 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_REPO", "repo_full_name must be between 1 and 200 characters"))
			return
		}
		gi.RepoFullName = repo
	}
	if req.IsEnabled != nil {
		gi.IsEnabled = *req.IsEnabled
	}
	if req.AutoLinkIssues != nil {
		gi.AutoLinkIssues = *req.AutoLinkIssues
	}
	if req.AutoTransitionStateID.set {
		if err := h.ensureStateInProject(r.Context(), projID, req.AutoTransitionStateID.value); err != nil {
			httpx.WriteError(w, err)
			return
		}
		gi.AutoTransitionStateID = req.AutoTransitionStateID.value
	}

	if err := h.db.QueryRow(r.Context(), `
		UPDATE git_integrations
		SET repo_full_name = $1, is_enabled = $2, auto_link_issues = $3, auto_transition_state_id = $4, updated_at = NOW()
		WHERE id = $5 AND project_id = $6 AND workspace_id = $7
		RETURNING updated_at
	`, gi.RepoFullName, gi.IsEnabled, gi.AutoLinkIssues, gi.AutoTransitionStateID, intID, projID, wsID).Scan(&gi.UpdatedAt); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, gi)
}

func (h *Handler) DeleteIntegration(w http.ResponseWriter, r *http.Request) {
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
	intID, err := httpx.ParseUUIDParam(r, "integrationId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "project admin permissions required to delete git integrations"))
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM git_integrations WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, intID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("git integration not found"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": intID})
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

func (h *Handler) ListIssueLinks(w http.ResponseWriter, r *http.Request) {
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

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, issue_id, integration_id, kind, ref_id, title, url, status, author_name, metadata, created_at, updated_at
		FROM issue_git_links
		WHERE workspace_id = $1 AND issue_id = $2
		ORDER BY created_at DESC
	`, wsID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]IssueGitLink, 0)
	for rows.Next() {
		var l IssueGitLink
		var metaBytes []byte
		if scanErr := rows.Scan(
			&l.ID, &l.WorkspaceID, &l.IssueID, &l.IntegrationID, &l.Kind, &l.RefID,
			&l.Title, &l.URL, &l.Status, &l.AuthorName, &metaBytes, &l.CreatedAt, &l.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		if len(metaBytes) == 0 {
			l.Metadata = json.RawMessage(`{}`)
		} else {
			l.Metadata = json.RawMessage(metaBytes)
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

type createIssueLinkRequest struct {
	Kind       string          `json:"kind"`
	RefID      string          `json:"ref_id"`
	Title      string          `json:"title"`
	URL        string          `json:"url"`
	Status     string          `json:"status"`
	AuthorName string          `json:"author_name"`
	Metadata   json.RawMessage `json:"metadata"`
}

func (h *Handler) CreateIssueLink(w http.ResponseWriter, r *http.Request) {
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create git links"))
		return
	}
	if err := h.ensureIssue(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createIssueLinkRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !validLinkKinds[kind] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_KIND", "kind must be one of commit, branch, pr, mr"))
		return
	}
	refID := strings.TrimSpace(req.RefID)
	if refID == "" || len(refID) > 200 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_REF_ID", "ref_id must be between 1 and 200 characters"))
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	cleanURL := ""
	if rawURL != "" {
		cleanURL = sanitizeExternalURL(rawURL)
		if cleanURL == "" {
			httpx.WriteError(w, httpx.BadRequest("INVALID_URL", "url must be a valid http or https URL"))
			return
		}
	}
	meta := json.RawMessage(`{}`)
	if len(req.Metadata) > 0 && strings.TrimSpace(string(req.Metadata)) != "null" {
		cleaned, mErr := validateIssueLinkMetadata(req.Metadata)
		if mErr != nil {
			httpx.WriteError(w, mErr)
			return
		}
		meta = cleaned
	}

	linkID := id.New()
	var l IssueGitLink
	var metaBytes []byte
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO issue_git_links (id, workspace_id, issue_id, kind, ref_id, title, url, status, author_name, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (issue_id, kind, ref_id)
		DO UPDATE SET title = EXCLUDED.title, url = EXCLUDED.url, status = EXCLUDED.status,
		              author_name = EXCLUDED.author_name, metadata = EXCLUDED.metadata, updated_at = NOW()
		RETURNING id, workspace_id, issue_id, integration_id, kind, ref_id, title, url, status, author_name, metadata, created_at, updated_at
	`, linkID, wsID, issueID, kind, refID, trimTitle(req.Title, 200), cleanURL, trimTitle(req.Status, 40), trimTitle(req.AuthorName, 120), []byte(meta)).Scan(
		&l.ID, &l.WorkspaceID, &l.IssueID, &l.IntegrationID, &l.Kind, &l.RefID,
		&l.Title, &l.URL, &l.Status, &l.AuthorName, &metaBytes, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	l.Metadata = json.RawMessage(metaBytes)
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "gitlink.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusCreated, l)
}

func (h *Handler) DeleteIssueLink(w http.ResponseWriter, r *http.Request) {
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
	linkID, err := httpx.ParseUUIDParam(r, "linkId")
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
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete git links"))
		return
	}
	if err := h.ensureIssue(r.Context(), wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_git_links WHERE id = $1 AND issue_id = $2 AND workspace_id = $3
	`, linkID, issueID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("git link not found"))
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "gitlink.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": linkID})
}

func validateIssueLinkMetadata(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return json.RawMessage(`{}`), nil
	}
	if len(raw) > maxIssueLinkMetadataBytes {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata exceeds 16 KiB limit")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata must be a JSON object")
	}
	if obj == nil {
		return json.RawMessage(`{}`), nil
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata must be a JSON object")
	}
	if len(b) > maxIssueLinkMetadataBytes {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata exceeds 16 KiB limit")
	}
	return json.RawMessage(b), nil
}

func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if token == "" || len(token) > 256 {
		httpx.WriteError(w, httpx.NotFound("webhook not found"))
		return
	}
	tokenHash := hashToken(token)
	lim := h.rateLimiter()
	now := time.Now().UTC()
	ipKey := "ip:" + httpx.ClientIP(r)
	if !lim.allow(ipKey, webhookIPLimitPerMin, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		httpx.WriteError(w, httpx.TooManyRequests("webhook rate limit exceeded"))
		return
	}
	tokKey := "tok:" + tokenHash
	if !lim.allow(tokKey, webhookTokenLimitPerMin, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		httpx.WriteError(w, httpx.TooManyRequests("webhook rate limit exceeded"))
		return
	}

	// Verify token existence and enabled status BEFORE reading up to 5 MiB request body.
	rec, err := h.lookupIntegrationByTokenHash(r.Context(), tokenHash)
	if err != nil || !rec.isEnabled {
		httpx.WriteError(w, httpx.NotFound("webhook not found"))
		return
	}
	intID := rec.id
	wsID := rec.wsID
	projID := rec.projID
	provider := rec.provider
	secretEnc := rec.secretEnc
	autoLink := rec.autoLink
	autoTransitionStateID := rec.autoTransitionStateID

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BODY", "failed to read request body"))
		return
	}
	if len(body) > maxWebhookBodyBytes {
		httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "webhook payload exceeds 5 MiB limit"))
		return
	}

	secret, err := decryptSecret(h.signingSecret, secretEnc)
	if err != nil {
		httpx.WriteError(w, httpx.Unauthorized("webhook authentication unavailable"))
		return
	}
	if !verifyWebhookRequest(provider, secret, r, body) {
		httpx.WriteError(w, httpx.Unauthorized("invalid webhook signature"))
		return
	}

	links := parseWebhookLinks(provider, r, body)
	if len(links) == 0 || !autoLink {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"received":     true,
			"links_upsert": 0,
			"transitioned": 0,
		})
		return
	}

	// Collect all unique issue identifiers mentioned across links.
	identSet := make(map[string]struct{})
	idents := make([]string, 0)
	for _, lk := range links {
		for _, ident := range lk.Issues {
			if _, ok := identSet[ident]; !ok {
				identSet[ident] = struct{}{}
				idents = append(idents, ident)
			}
		}
	}
	if len(idents) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"received":     true,
			"links_upsert": 0,
			"transitioned": 0,
		})
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, identifier, state_id FROM issues
		WHERE workspace_id = $1 AND project_id = $2 AND identifier = ANY($3)
	`, wsID, projID, idents)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	type issueInfo struct {
		id      uuid.UUID
		stateID uuid.UUID
	}
	issueByIdent := make(map[string]issueInfo, len(idents))
	for rows.Next() {
		var iid, sid uuid.UUID
		var ident string
		if scanErr := rows.Scan(&iid, &ident, &sid); scanErr != nil {
			rows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		issueByIdent[ident] = issueInfo{id: iid, stateID: sid}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	upserted := 0
	transitioned := 0
	transitionedIssues := make(map[uuid.UUID]struct{})
	canTransition := false
	if autoTransitionStateID != nil {
		var ok bool
		if err := h.db.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)
		`, *autoTransitionStateID, projID).Scan(&ok); err == nil {
			canTransition = ok
		}
	}

	for _, lk := range links {
		metaBytes, _ := json.Marshal(lk.Metadata)
		for _, ident := range lk.Issues {
			info, ok := issueByIdent[ident]
			if !ok {
				continue
			}
			if _, err := h.db.Exec(r.Context(), `
				INSERT INTO issue_git_links (id, workspace_id, issue_id, integration_id, kind, ref_id, title, url, status, author_name, metadata)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				ON CONFLICT (issue_id, kind, ref_id)
				DO UPDATE SET title = EXCLUDED.title, url = EXCLUDED.url, status = EXCLUDED.status,
				              author_name = EXCLUDED.author_name, metadata = EXCLUDED.metadata, updated_at = NOW()
			`, id.New(), wsID, info.id, intID, lk.Kind, lk.RefID, lk.Title, lk.URL, lk.Status, lk.AuthorName, metaBytes); err != nil {
				continue
			}
			upserted++
			h.broker.Publish(r.Context(), realtime.Event{
				Type:        "gitlink.updated",
				WorkspaceID: wsID,
				ProjectID:   &projID,
				EntityID:    &info.id,
			})

			if lk.Merged && canTransition && autoTransitionStateID != nil && info.stateID != *autoTransitionStateID {
				if _, already := transitionedIssues[info.id]; already {
					continue
				}
				if _, err := h.db.Exec(r.Context(), `
					UPDATE issues SET state_id = $1, updated_at = NOW()
					WHERE id = $2 AND workspace_id = $3 AND project_id = $4
				`, *autoTransitionStateID, info.id, wsID, projID); err == nil {
					oldVal, _ := json.Marshal(info.stateID.String())
					newVal, _ := json.Marshal(autoTransitionStateID.String())
					_, _ = h.db.Exec(r.Context(), `
						INSERT INTO issue_activities (id, issue_id, actor_id, action, field, old_value, new_value)
						VALUES ($1, $2, NULL, 'state_changed', 'state_id', $3, $4)
					`, id.New(), info.id, oldVal, newVal)
					transitionedIssues[info.id] = struct{}{}
					transitioned++
					if h.redis != nil {
						h.redis.Del(r.Context(), "if:cache:proj:"+projID.String()+":meta")
					}
					h.broker.Publish(r.Context(), realtime.Event{
						Type:        "issue.updated",
						WorkspaceID: wsID,
						ProjectID:   &projID,
						EntityID:    &info.id,
					})
					var title string
					var assigneeID, reporterID *uuid.UUID
					if qErr := h.db.QueryRow(r.Context(), `
						SELECT title, assignee_id, reporter_id FROM issues WHERE id = $1 AND workspace_id = $2
					`, info.id, wsID).Scan(&title, &assigneeID, &reporterID); qErr == nil {
						notified := make(map[uuid.UUID]struct{})
						for _, uid := range []*uuid.UUID{assigneeID, reporterID} {
							if uid == nil {
								continue
							}
							if _, dup := notified[*uid]; dup {
								continue
							}
							notified[*uid] = struct{}{}
							_, _ = inbox.Notify(r.Context(), h.db, h.broker, inbox.NotifyInput{
								WorkspaceID: wsID,
								ProjectID:   &projID,
								UserID:      *uid,
								Kind:        inbox.KindStateChanged,
								EntityType:  inbox.EntityIssue,
								EntityID:    &info.id,
								Title:       "State changed on " + ident + ": " + title,
							})
						}
					}
					_ = automation.Dispatch(r.Context(), h.db, h.broker, automation.Event{
						WorkspaceID: wsID,
						ProjectID:   &projID,
						IssueID:     &info.id,
						Trigger:     "issue.updated",
						Data: map[string]any{
							"identifier":        ident,
							"state_id":          autoTransitionStateID.String(),
							"previous_state_id": info.stateID.String(),
							"source":            "gitlink",
						},
					})
				}
			}
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"received":     true,
		"links_upsert": upserted,
		"transitioned": transitioned,
	})
}
