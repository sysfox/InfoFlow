package pageext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	maxBodyBytes     = 2 << 20 // 2 MiB
	maxTitleRunes    = 300
	maxContentBytes  = 512 << 10 // 512 KiB
)

// Handler serves Phase 3 extended page collaboration endpoints:
// links/backlinks, inline comments, reactions, versions, templates, and public shares.
type Handler struct {
	db            *db.Manager
	broker        *realtime.Broker
	svc           storage.Service
	signingSecret string
}

// NewHandler creates a new pageext Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// WithStorageService configures storage signing for author avatar URLs.
func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	return h
}

// WithSigningSecret configures the HMAC secret for author avatar URLs.
func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

// RegisterRoutes mounts authenticated page extension routes on the provided chi router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	// Links & backlinks
	r.Get("/workspaces/{wsId}/pages/{pageId}/links", h.GetLinks)
	r.Put("/workspaces/{wsId}/pages/{pageId}/links", h.PutLinks)
	r.Get("/workspaces/{wsId}/pages/{pageId}/backlinks", h.GetBacklinks)
	r.Get("/workspaces/{wsId}/entities/{targetType}/{targetId}/backlinks", h.GetEntityBacklinks)

	// Threaded & resolvable comments
	r.Get("/workspaces/{wsId}/pages/{pageId}/comments", h.ListComments)
	r.Post("/workspaces/{wsId}/pages/{pageId}/comments", h.CreateComment)
	r.Patch("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}", h.UpdateComment)
	r.Delete("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}", h.DeleteComment)
	r.Post("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}/resolve", h.ResolveComment)

	// Reactions
	r.Get("/workspaces/{wsId}/pages/{pageId}/reactions", h.ListReactions)
	r.Post("/workspaces/{wsId}/pages/{pageId}/reactions", h.AddReaction)
	r.Delete("/workspaces/{wsId}/pages/{pageId}/reactions", h.RemoveReaction)

	// Versions
	r.Get("/workspaces/{wsId}/pages/{pageId}/versions", h.ListVersions)
	r.Post("/workspaces/{wsId}/pages/{pageId}/versions", h.CreateVersion)
	r.Get("/workspaces/{wsId}/pages/{pageId}/versions/{versionId}", h.GetVersion)
	r.Post("/workspaces/{wsId}/pages/{pageId}/versions/{versionId}/restore", h.RestoreVersion)

	// Templates
	r.Get("/workspaces/{wsId}/page-templates", h.ListTemplates)
	r.Post("/workspaces/{wsId}/page-templates", h.CreateTemplate)
	r.Patch("/workspaces/{wsId}/page-templates/{templateId}", h.UpdateTemplate)
	r.Delete("/workspaces/{wsId}/page-templates/{templateId}", h.DeleteTemplate)
	r.Post("/workspaces/{wsId}/page-templates/{templateId}/instantiate", h.InstantiateTemplate)

	// Shares (management)
	r.Get("/workspaces/{wsId}/pages/{pageId}/shares", h.ListShares)
	r.Post("/workspaces/{wsId}/pages/{pageId}/shares", h.CreateShare)
	r.Delete("/workspaces/{wsId}/pages/{pageId}/shares/{shareId}", h.DeleteShare)
}

// RegisterPublicRoutes mounts unauthenticated public read-only share routes.
func (h *Handler) RegisterPublicRoutes(r chi.Router) {
	r.Get("/public/pages/{token}", h.ViewPublicShare)
}

// AuthorSummary represents a lightweight user summary for comments/versions.
type AuthorSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
}

type scopeAccess struct {
	wsRole   string
	canRead  bool
	canWrite bool
	canAdmin bool
}

type pageMeta struct {
	id          uuid.UUID
	workspaceID uuid.UUID
	projectID   *uuid.UUID
	title       string
	isLocked    bool
	updatedAt   time.Time
}

func (h *Handler) resolveScopeAccess(ctx context.Context, wsID uuid.UUID, projectID *uuid.UUID, userID uuid.UUID) (scopeAccess, error) {
	if projectID == nil {
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil {
			return scopeAccess{}, err
		}
		if wsRole == auth.RoleGuest {
			return scopeAccess{wsRole: wsRole}, nil
		}
		return scopeAccess{
			wsRole:   wsRole,
			canRead:  true,
			canWrite: true,
			canAdmin: auth.IsWorkspaceManager(wsRole),
		}, nil
	}
	access, err := auth.GetProjectAccess(ctx, h.db, wsID, *projectID, userID)
	if err != nil {
		return scopeAccess{}, err
	}
	return scopeAccess{
		wsRole:   access.WorkspaceRole,
		canRead:  access.CanRead,
		canWrite: access.CanWrite,
		canAdmin: access.CanAdmin,
	}, nil
}

func (h *Handler) requirePageAccess(r *http.Request, write bool) (pageMeta, scopeAccess, auth.Principal, error) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return pageMeta{}, scopeAccess{}, auth.Principal{}, err
	}
	pageID, err := httpx.ParseUUIDParam(r, "pageId")
	if err != nil {
		return pageMeta{}, scopeAccess{}, auth.Principal{}, err
	}
	principal := auth.MustPrincipal(r.Context())

	var pm pageMeta
	err = h.db.QueryRow(r.Context(), `
		SELECT id, workspace_id, project_id, title, is_locked, updated_at
		FROM pages
		WHERE id = $1 AND workspace_id = $2
	`, pageID, wsID).Scan(&pm.id, &pm.workspaceID, &pm.projectID, &pm.title, &pm.isLocked, &pm.updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pageMeta{}, scopeAccess{}, principal, httpx.NotFound("page not found")
		}
		return pageMeta{}, scopeAccess{}, principal, err
	}

	access, err := h.resolveScopeAccess(r.Context(), wsID, pm.projectID, principal.UserID)
	if err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return pageMeta{}, scopeAccess{}, principal, httpx.NotFound("page not found")
		}
		return pageMeta{}, scopeAccess{}, principal, err
	}
	if !access.canRead {
		return pageMeta{}, scopeAccess{}, principal, httpx.NotFound("page not found")
	}
	if write && !access.canWrite {
		return pageMeta{}, scopeAccess{}, principal, httpx.Forbidden("FORBIDDEN", "insufficient permissions to modify this page")
	}
	return pm, access, principal, nil
}

func (h *Handler) buildAuthor(ctx context.Context, userID *uuid.UUID, name, color, avBackend, avBucket, avKey, avCT *string) *AuthorSummary {
	if userID == nil {
		return nil
	}
	var n, c, b, bk, k, ct string
	if name != nil {
		n = *name
	}
	if color != nil {
		c = *color
	}
	if avBackend != nil {
		b = *avBackend
	}
	if avBucket != nil {
		bk = *avBucket
	}
	if avKey != nil {
		k = *avKey
	}
	if avCT != nil {
		ct = *avCT
	}
	return &AuthorSummary{
		ID:          *userID,
		Name:        n,
		AvatarColor: c,
		AvatarURL:   storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, *userID, b, bk, k, ct),
	}
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, maxBodyBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if dec.More() {
		return httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

func mapKeys(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (h *Handler) publishEvent(ctx context.Context, evType string, wsID uuid.UUID, projID *uuid.UUID, entityID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        evType,
		WorkspaceID: wsID,
		ProjectID:   projID,
		EntityID:    entityID,
	})
}
