package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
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
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	slugRe        = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	nonSlugCharRe = regexp.MustCompile(`[^a-z0-9]+`)
	avatarPalette = []string{"#3f76ff", "#10b981", "#f59e0b", "#ef4444", "#8b5cf6", "#06b6d4", "#ec4899"}
)

type Handler struct {
	db            *db.Manager
	redis         *redisx.Client
	sessions      *auth.SessionStore
	cookieCfg     auth.CookieConfig
	broker        *realtime.Broker
	store         storage.ObjectStore
	svc           storage.Service
	signingSecret string
}

func NewHandler(db *db.Manager, redis *redisx.Client, sessions *auth.SessionStore, cookieCfg auth.CookieConfig, broker *realtime.Broker) *Handler {
	return &Handler{
		db:        db,
		redis:     redis,
		sessions:  sessions,
		cookieCfg: cookieCfg,
		broker:    broker,
	}
}

func (h *Handler) WithStorage(store storage.ObjectStore) *Handler {
	h.store = store
	return h
}

func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	if svc != nil {
		svc.RegisterUsageProvider(workspaceLogoUsageProvider{db: h.db})
	}
	return h
}

func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

const (
	wsCleanupTimeout    = 2 * time.Minute
	wsCleanupMaxRetries = 3
)

var workspaceAttachmentCategories = []string{
	storage.CategoryImages,
	storage.CategoryDocs,
	storage.CategoryModels,
	storage.CategoryArchives,
	storage.CategoryOther,
}

func buildWorkspaceFallbackPrefixes(keyPrefix, bucket string, wsID uuid.UUID) []storage.ObjectRef {
	ws := wsID.String()
	prefixes := make([]storage.ObjectRef, 0, len(workspaceAttachmentCategories)+2)
	for _, cat := range workspaceAttachmentCategories {
		if p, err := storage.BuildPrefix(keyPrefix, storage.DomainAttachments, cat, ws); err == nil {
			prefixes = append(prefixes, storage.ObjectRef{
				Backend: storage.BackendS3,
				Bucket:  bucket,
				Key:     p,
			})
		}
	}
	if p, err := storage.BuildPrefix(keyPrefix, storage.DomainCompute, "bundles", ws); err == nil {
		prefixes = append(prefixes, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     p,
		})
	}
	if p, err := storage.BuildPrefix(keyPrefix, storage.DomainCompute, "outputs", ws); err == nil {
		prefixes = append(prefixes, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     p,
		})
	}
	if p, err := storage.BuildPrefix(keyPrefix, storage.DomainLogos, "workspaces", ws); err == nil {
		prefixes = append(prefixes, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     p,
		})
	}
	return prefixes
}

func dedupeObjectRefs(refs []storage.ObjectRef) []storage.ObjectRef {
	seen := make(map[string]struct{}, len(refs))
	out := make([]storage.ObjectRef, 0, len(refs))
	for _, ref := range refs {
		if ref.Key == "" {
			continue
		}
		k := ref.Backend + "\x00" + ref.Bucket + "\x00" + ref.Key
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ref)
	}
	return out
}

func retryStorageOp(ctx context.Context, op func() error) error {
	var err error
	backoff := 200 * time.Millisecond
	for attempt := 1; attempt <= wsCleanupMaxRetries; attempt++ {
		err = op()
		if err == nil {
			return nil
		}
		if errors.Is(err, storage.ErrNotConfigured) || errors.Is(err, storage.ErrBucketMismatch) || errors.Is(err, storage.ErrInvalidKey) {
			return err
		}
		if attempt == wsCleanupMaxRetries || ctx.Err() != nil {
			return err
		}
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		backoff *= 2
	}
	return err
}

func cleanupWorkspaceS3(ctx context.Context, svc storage.Service, wsID uuid.UUID, refs, prefixes []storage.ObjectRef) {
	if svc == nil || !svc.HasReadableS3() {
		return
	}
	for _, ref := range dedupeObjectRefs(refs) {
		if err := retryStorageOp(ctx, func() error {
			return svc.DeleteObject(ctx, ref)
		}); err != nil {
			slog.Warn("failed to remove workspace S3 object", "workspace_id", wsID, "storage_key", ref.Key, "err", err)
		}
	}
	for _, prefix := range dedupeObjectRefs(prefixes) {
		if err := retryStorageOp(ctx, func() error {
			_, dErr := svc.DeletePrefix(ctx, prefix)
			return dErr
		}); err != nil {
			slog.Warn("failed to remove workspace S3 prefix", "workspace_id", wsID, "storage_prefix", prefix.Key, "err", err)
		}
	}
}

type Workspace struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	OwnerID     uuid.UUID `json:"owner_id"`
	Role        string    `json:"role"`
	LogoURL     string    `json:"logo_url"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Member struct {
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
	Role        string    `json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

type Invite struct {
	ID          uuid.UUID   `json:"id"`
	WorkspaceID uuid.UUID   `json:"workspace_id"`
	Email       *string     `json:"email"`
	Role        string      `json:"role"`
	ProjectIDs  []uuid.UUID `json:"project_ids"`
	MaxUses     *int        `json:"max_uses"`
	UseCount    int         `json:"use_count"`
	InvitedBy   uuid.UUID   `json:"invited_by"`
	ExpiresAt   time.Time   `json:"expires_at"`
	CreatedAt   time.Time   `json:"created_at"`
}

type InvitePreview struct {
	WorkspaceName     string    `json:"workspace_name"`
	WorkspaceSlug     string    `json:"workspace_slug"`
	Role              string    `json:"role"`
	InviterName       string    `json:"inviter_name,omitempty"`
	TargetProjectName string    `json:"target_project_name,omitempty"`
	ProjectNames      []string  `json:"project_names,omitempty"`
	EmailRequired     bool      `json:"email_required"`
	EmailHint         string    `json:"email_hint,omitempty"`
	ExpiresAt         time.Time `json:"expires_at"`
}

type AcceptedUser struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
}

type AcceptInviteResponse struct {
	WorkspaceID   uuid.UUID    `json:"workspace_id"`
	WorkspaceName string       `json:"workspace_name"`
	WorkspaceSlug string       `json:"workspace_slug"`
	Role          string       `json:"role"`
	User          AcceptedUser `json:"user"`
	Token         string       `json:"token,omitempty"`
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	principal := auth.MustPrincipal(r.Context())

	rows, err := h.db.Query(r.Context(), `
		SELECT w.id, w.name, w.slug, w.description, w.owner_id, wm.role,
		       w.logo_storage_backend, w.logo_storage_bucket, w.logo_storage_key, w.logo_content_type,
		       w.created_at, w.updated_at
		FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE wm.user_id = $1
		ORDER BY w.created_at ASC
	`, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := []Workspace{}
	for rows.Next() {
		var ws Workspace
		var lgBackend, lgBucket, lgKey, lgCT string
		if err := rows.Scan(
			&ws.ID, &ws.Name, &ws.Slug, &ws.Description, &ws.OwnerID, &ws.Role,
			&lgBackend, &lgBucket, &lgKey, &lgCT,
			&ws.CreatedAt, &ws.UpdatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		ws.LogoURL = storage.ResolveWorkspaceLogoURL(r.Context(), h.svc, h.signingSecret, ws.ID, lgBackend, lgBucket, lgKey, lgCT)
		items = append(items, ws)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	principal := auth.MustPrincipal(r.Context())

	var req struct {
		Name        string  `json:"name"`
		Slug        *string `json:"slug"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "workspace name must be between 1 and 120 characters"))
		return
	}

	description := ""
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
		if len(description) > 1000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 1000 characters"))
			return
		}
	}

	explicitSlug := false
	slug := ""
	if req.Slug != nil && strings.TrimSpace(*req.Slug) != "" {
		explicitSlug = true
		slug = strings.ToLower(strings.TrimSpace(*req.Slug))
		if !isValidSlug(slug) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SLUG", "slug must be 2-64 lowercase alphanumeric characters or internal hyphens"))
			return
		}
	} else {
		slug = generateSlug(name)
	}

	var ws Workspace
	maxAttempts := 1
	if !explicitSlug {
		maxAttempts = 5
	}

	baseSlug := slug
	for attempt := 0; attempt < maxAttempts; attempt++ {
		candidate := baseSlug
		if attempt > 0 {
			suffix := randomHex(2)
			maxBase := 64 - len(suffix) - 1
			if len(baseSlug) > maxBase {
				candidate = strings.TrimRight(baseSlug[:maxBase], "-") + "-" + suffix
			} else {
				candidate = baseSlug + "-" + suffix
			}
		}

		tx, err := h.db.Begin(r.Context())
		if err != nil {
			httpx.WriteError(w, err)
			return
		}

		wsID := id.New()
		err = tx.QueryRow(r.Context(), `
			INSERT INTO workspaces (id, name, slug, description, owner_id)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, name, slug, description, owner_id, created_at, updated_at
		`, wsID, name, candidate, description, principal.UserID).Scan(
			&ws.ID, &ws.Name, &ws.Slug, &ws.Description, &ws.OwnerID, &ws.CreatedAt, &ws.UpdatedAt,
		)
		if err != nil {
			_ = tx.Rollback(r.Context())
			if isUniqueViolation(err) {
				if explicitSlug || attempt == maxAttempts-1 {
					httpx.WriteError(w, httpx.Conflict("SLUG_TAKEN", "workspace slug is already in use"))
					return
				}
				continue
			}
			httpx.WriteError(w, err)
			return
		}

		_, err = tx.Exec(r.Context(), `
			INSERT INTO workspace_members (workspace_id, user_id, role)
			VALUES ($1, $2, $3)
		`, wsID, principal.UserID, auth.RoleOwner)
		if err != nil {
			_ = tx.Rollback(r.Context())
			httpx.WriteError(w, err)
			return
		}

		if err := tx.Commit(r.Context()); err != nil {
			httpx.WriteError(w, err)
			return
		}

		ws.Role = auth.RoleOwner
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelInfo,
			Category:    sysaudit.CategoryWorkspace,
			Action:      "workspace.created",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "created workspace",
			ActorUserID: &principal.UserID,
			ActorEmail:  principal.Email,
			ActorName:   principal.Name,
			WorkspaceID: &ws.ID,
			TargetType:  "workspace",
			TargetID:    ws.ID.String(),
			TargetLabel: ws.Name,
			Details:     map[string]any{"slug": ws.Slug},
		})
		httpx.WriteJSON(w, http.StatusCreated, ws)
		return
	}
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	var ws Workspace
	var lgBackend, lgBucket, lgKey, lgCT string
	err = h.db.QueryRow(r.Context(), `
		SELECT w.id, w.name, w.slug, w.description, w.owner_id, wm.role,
		       w.logo_storage_backend, w.logo_storage_bucket, w.logo_storage_key, w.logo_content_type,
		       w.created_at, w.updated_at
		FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE w.id = $1 AND wm.user_id = $2
	`, wsID, principal.UserID).Scan(
		&ws.ID, &ws.Name, &ws.Slug, &ws.Description, &ws.OwnerID, &ws.Role,
		&lgBackend, &lgBucket, &lgKey, &lgCT,
		&ws.CreatedAt, &ws.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("workspace not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	ws.LogoURL = storage.ResolveWorkspaceLogoURL(r.Context(), h.svc, h.signingSecret, ws.ID, lgBackend, lgBucket, lgKey, lgCT)

	httpx.WriteJSON(w, http.StatusOK, ws)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	wsRole, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req struct {
		Name        *string `json:"name"`
		Slug        *string `json:"slug"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 120 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "workspace name must be between 1 and 120 characters"))
			return
		}
		name = &trimmed
	}

	var slug *string
	if req.Slug != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*req.Slug))
		if !isValidSlug(trimmed) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SLUG", "slug must be 2-64 lowercase alphanumeric characters or internal hyphens"))
			return
		}
		slug = &trimmed
	}

	var description *string
	if req.Description != nil {
		trimmed := strings.TrimSpace(*req.Description)
		if len(trimmed) > 1000 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 1000 characters"))
			return
		}
		description = &trimmed
	}

	var ws Workspace
	var lgBackend, lgBucket, lgKey, lgCT string
	err = h.db.QueryRow(r.Context(), `
		UPDATE workspaces
		SET name        = COALESCE($2, name),
		    slug        = COALESCE($3, slug),
		    description = COALESCE($4, description),
		    updated_at  = NOW()
		WHERE id = $1
		RETURNING id, name, slug, description, owner_id,
		          logo_storage_backend, logo_storage_bucket, logo_storage_key, logo_content_type,
		          created_at, updated_at
	`, wsID, name, slug, description).Scan(
		&ws.ID, &ws.Name, &ws.Slug, &ws.Description, &ws.OwnerID,
		&lgBackend, &lgBucket, &lgKey, &lgCT,
		&ws.CreatedAt, &ws.UpdatedAt,
	)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.WriteError(w, httpx.Conflict("SLUG_TAKEN", "workspace slug is already in use"))
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("workspace not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	ws.Role = wsRole
	ws.LogoURL = storage.ResolveWorkspaceLogoURL(r.Context(), h.svc, h.signingSecret, ws.ID, lgBackend, lgBucket, lgKey, lgCT)
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryWorkspace,
		Action:      "workspace.updated",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "updated workspace settings",
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		WorkspaceID: &ws.ID,
		TargetType:  "workspace",
		TargetID:    ws.ID.String(),
		TargetLabel: ws.Name,
		Details:     map[string]any{"slug": ws.Slug},
	})
	httpx.WriteJSON(w, http.StatusOK, ws)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// Collect attachment storage refs before cascade deletion so files are cleaned up post-commit.
	attRows, err := tx.Query(r.Context(), `
		SELECT storage_backend, storage_bucket, storage_key FROM attachments WHERE workspace_id = $1
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var localKeys []string
	var s3Refs []storage.ObjectRef
	for attRows.Next() {
		var ref storage.ObjectRef
		if scanErr := attRows.Scan(&ref.Backend, &ref.Bucket, &ref.Key); scanErr != nil {
			attRows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		if ref.Backend == storage.BackendS3 {
			s3Refs = append(s3Refs, ref)
		} else {
			localKeys = append(localKeys, ref.Key)
		}
	}
	if err := attRows.Err(); err != nil {
		attRows.Close()
		httpx.WriteError(w, err)
		return
	}
	attRows.Close()

	// Collect S3 compute bundles and output prefixes before cascade deletion.
	bundleRows, err := tx.Query(r.Context(), `
		SELECT storage_backend, storage_bucket, storage_key
		FROM compute_bundles
		WHERE workspace_id = $1 AND storage_backend = 's3' AND storage_key <> ''
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for bundleRows.Next() {
		var ref storage.ObjectRef
		if scanErr := bundleRows.Scan(&ref.Backend, &ref.Bucket, &ref.Key); scanErr != nil {
			bundleRows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		s3Refs = append(s3Refs, ref)
	}
	if err := bundleRows.Err(); err != nil {
		bundleRows.Close()
		httpx.WriteError(w, err)
		return
	}
	bundleRows.Close()

	var s3Prefixes []storage.ObjectRef
	jobRows, err := tx.Query(r.Context(), `
		SELECT artifacts_storage_bucket, artifacts_storage_prefix
		FROM compute_jobs
		WHERE workspace_id = $1 AND artifacts_storage_backend = 's3' AND artifacts_storage_prefix <> ''
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for jobRows.Next() {
		var bucket, prefix string
		if scanErr := jobRows.Scan(&bucket, &prefix); scanErr != nil {
			jobRows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		s3Prefixes = append(s3Prefixes, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     prefix,
		})
	}
	if err := jobRows.Err(); err != nil {
		jobRows.Close()
		httpx.WriteError(w, err)
		return
	}
	jobRows.Close()

	// Collect workspace logo and cascaded project logos before deletion.
	var wsLogoBackend, wsLogoBucket, wsLogoKey string
	if logoErr := tx.QueryRow(r.Context(), `
		SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key
		FROM workspaces WHERE id = $1
	`, wsID).Scan(&wsLogoBackend, &wsLogoBucket, &wsLogoKey); logoErr == nil && strings.TrimSpace(wsLogoKey) != "" {
		if wsLogoBackend == storage.BackendS3 {
			s3Refs = append(s3Refs, storage.ObjectRef{Backend: wsLogoBackend, Bucket: wsLogoBucket, Key: wsLogoKey})
		} else {
			localKeys = append(localKeys, wsLogoKey)
		}
	}
	projLogoRows, err := tx.Query(r.Context(), `
		SELECT logo_storage_backend, logo_storage_bucket, logo_storage_key
		FROM projects
		WHERE workspace_id = $1 AND logo_storage_key <> ''
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for projLogoRows.Next() {
		var ref storage.ObjectRef
		if scanErr := projLogoRows.Scan(&ref.Backend, &ref.Bucket, &ref.Key); scanErr != nil {
			projLogoRows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		if ref.Backend == storage.BackendS3 {
			s3Refs = append(s3Refs, ref)
		} else {
			localKeys = append(localKeys, ref.Key)
		}
	}
	if err := projLogoRows.Err(); err != nil {
		projLogoRows.Close()
		httpx.WriteError(w, err)
		return
	}
	projLogoRows.Close()

	// Delete issues before workspace so issues.state_id ON DELETE RESTRICT cannot trip during cascade.
	if _, err := tx.Exec(r.Context(), "DELETE FROM issues WHERE workspace_id = $1", wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := tx.Exec(r.Context(), "DELETE FROM workspaces WHERE id = $1", wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("workspace not found"))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if h.store != nil || h.svc != nil {
		for _, key := range localKeys {
			var delErr error
			if h.store != nil {
				delErr = h.store.Delete(r.Context(), key)
			} else if h.svc != nil {
				delErr = h.svc.DeleteObject(r.Context(), storage.ObjectRef{Backend: storage.BackendLocal, Key: key})
			}
			if delErr != nil {
				slog.Warn("failed to remove workspace attachment object", "workspace_id", wsID, "storage_key", key, "err", delErr)
			}
		}
	}

	if h.svc != nil && h.svc.HasReadableS3() {
		fallbacks := buildWorkspaceFallbackPrefixes(h.svc.CurrentSettings().KeyPrefix, h.svc.CurrentBucket(), wsID)
		allPrefixes := append(s3Prefixes, fallbacks...)
		svc := h.svc
		refsCopy := append([]storage.ObjectRef(nil), s3Refs...)
		prefixesCopy := append([]storage.ObjectRef(nil), allPrefixes...)
		go func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), wsCleanupTimeout)
			defer cancel()
			cleanupWorkspaceS3(cleanupCtx, svc, wsID, refsCopy, prefixesCopy)
		}()
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "workspace.deleted",
		WorkspaceID: wsID,
		EntityID:    &wsID,
	})

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelWarn,
		Category:    sysaudit.CategoryWorkspace,
		Action:      "workspace.deleted",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "deleted workspace",
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		TargetType:  "workspace",
		TargetID:    wsID.String(),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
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

	var rows pgx.Rows
	if wsRole == auth.RoleGuest {
		rows, err = h.db.Query(r.Context(), `
			SELECT u.id, u.email, u.name, u.avatar_color,
			       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
			       wm.role, wm.joined_at
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2
		`, wsID, principal.UserID)
	} else {
		rows, err = h.db.Query(r.Context(), `
			SELECT u.id, u.email, u.name, u.avatar_color,
			       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
			       wm.role, wm.joined_at
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1
			ORDER BY
				CASE wm.role
					WHEN 'owner' THEN 1
					WHEN 'admin' THEN 2
					WHEN 'member' THEN 3
					WHEN 'guest' THEN 4
					ELSE 5
				END ASC,
				wm.joined_at ASC
		`, wsID)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	members := []Member{}
	for rows.Next() {
		var m Member
		var avBackend, avBucket, avKey, avCT string
		if err := rows.Scan(&m.UserID, &m.Email, &m.Name, &m.AvatarColor, &avBackend, &avBucket, &avKey, &avCT, &m.Role, &m.JoinedAt); err != nil {
			httpx.WriteError(w, err)
			return
		}
		m.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, m.UserID, avBackend, avBucket, avKey, avCT)
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, members)
}

func (h *Handler) UpdateMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	callerRole, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req struct {
		Role string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	newRole := strings.TrimSpace(req.Role)
	if !isValidWorkspaceRole(newRole) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "role must be one of owner, admin, member, guest"))
		return
	}
	if callerRole == auth.RoleAdmin && newRole == auth.RoleOwner {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "admins cannot promote members to owner"))
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var currentRole string
	err = tx.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
		FOR UPDATE
	`, wsID, targetUserID).Scan(&currentRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("member not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if callerRole == auth.RoleAdmin && currentRole == auth.RoleOwner {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "admins cannot modify workspace owners"))
		return
	}

	if currentRole == auth.RoleOwner && newRole != auth.RoleOwner {
		remainingOwners, err := lockRemainingOwners(r.Context(), tx, wsID, targetUserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if len(remainingOwners) == 0 {
			httpx.WriteError(w, httpx.Conflict("LAST_OWNER", "cannot demote the last workspace owner"))
			return
		}
		if err := reassignWorkspaceOwnerIfNeeded(r.Context(), tx, wsID, targetUserID, remainingOwners[0]); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var member Member
	var avBackend, avBucket, avKey, avCT string
	err = tx.QueryRow(r.Context(), `
		UPDATE workspace_members wm
		SET role = $3
		FROM users u
		WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.id = wm.user_id
		RETURNING u.id, u.email, u.name, u.avatar_color,
		          u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		          wm.role, wm.joined_at
	`, wsID, targetUserID, newRole).Scan(
		&member.UserID, &member.Email, &member.Name, &member.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&member.Role, &member.JoinedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	member.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, member.UserID, avBackend, avBucket, avKey, avCT)

	if err := reconcileProjectRoles(r.Context(), tx, wsID, targetUserID, currentRole, newRole); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.updated",
		WorkspaceID: wsID,
		EntityID:    &targetUserID,
	})

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "workspace.member.role_updated",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "updated workspace member role",
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		WorkspaceID: &wsID,
		TargetType:  "user",
		TargetID:    targetUserID.String(),
		TargetLabel: member.Email,
		Details:     map[string]any{"role": member.Role},
	})
	httpx.WriteJSON(w, http.StatusOK, member)
}

func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	callerRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	isSelf := principal.UserID == targetUserID
	if !isSelf && !auth.IsWorkspaceManager(callerRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions"))
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var currentRole string
	err = tx.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
		FOR UPDATE
	`, wsID, targetUserID).Scan(&currentRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("member not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if !isSelf && callerRole == auth.RoleAdmin && currentRole == auth.RoleOwner {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "admins cannot remove workspace owners"))
		return
	}

	if currentRole == auth.RoleOwner {
		remainingOwners, err := lockRemainingOwners(r.Context(), tx, wsID, targetUserID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if len(remainingOwners) == 0 {
			httpx.WriteError(w, httpx.Conflict("LAST_OWNER", "cannot remove the last workspace owner"))
			return
		}
		if err := reassignWorkspaceOwnerIfNeeded(r.Context(), tx, wsID, targetUserID, remainingOwners[0]); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if _, err := tx.Exec(r.Context(), `
		DELETE FROM project_members pm
		USING projects p
		WHERE pm.project_id = p.id AND p.workspace_id = $1 AND pm.user_id = $2
	`, wsID, targetUserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(r.Context(), `
		DELETE FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
	`, wsID, targetUserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.removed",
		WorkspaceID: wsID,
		EntityID:    &targetUserID,
	})

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelWarn,
		Category:    sysaudit.CategoryUser,
		Action:      "workspace.member.removed",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "removed workspace member",
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		WorkspaceID: &wsID,
		TargetType:  "user",
		TargetID:    targetUserID.String(),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListInvites(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, email, role, project_ids, max_uses, use_count, invited_by, expires_at, created_at
		FROM workspace_invites
		WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	invites := []Invite{}
	for rows.Next() {
		var inv Invite
		if err := rows.Scan(
			&inv.ID, &inv.WorkspaceID, &inv.Email, &inv.Role, &inv.ProjectIDs,
			&inv.MaxUses, &inv.UseCount, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if inv.ProjectIDs == nil {
			inv.ProjectIDs = []uuid.UUID{}
		}
		invites = append(invites, inv)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, invites)
}

func (h *Handler) CreateInvite(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req struct {
		Email          *string     `json:"email"`
		Role           string      `json:"role"`
		ProjectIDs     []uuid.UUID `json:"project_ids"`
		ExpiresInHours *int        `json:"expires_in_hours"`
		MaxUses        *int        `json:"max_uses"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	role := strings.TrimSpace(req.Role)
	if role != auth.RoleAdmin && role != auth.RoleMember && role != auth.RoleGuest {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "invite role must be one of admin, member, guest"))
		return
	}

	var email *string
	if req.Email != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*req.Email))
		if trimmed != "" {
			if !isValidEmail(trimmed) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_EMAIL", "invalid email address"))
				return
			}
			email = &trimmed
		}
	}

	var maxUses *int
	if email != nil {
		one := 1
		maxUses = &one
	} else if req.MaxUses != nil {
		if *req.MaxUses <= 0 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MAX_USES", "max_uses must be a positive integer"))
			return
		}
		v := *req.MaxUses
		maxUses = &v
	}

	expiresInHours := 168
	if req.ExpiresInHours != nil {
		if *req.ExpiresInHours < 1 || *req.ExpiresInHours > 8760 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_EXPIRY", "expires_in_hours must be between 1 and 8760"))
			return
		}
		expiresInHours = *req.ExpiresInHours
	}
	expiresAt := time.Now().UTC().Add(time.Duration(expiresInHours) * time.Hour)

	projectIDs := dedupeUUIDs(req.ProjectIDs)
	if len(projectIDs) > 0 {
		var matched int
		if err := h.db.QueryRow(r.Context(), `
			SELECT COUNT(*) FROM projects
			WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, projectIDs).Scan(&matched); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if matched != len(projectIDs) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PROJECT", "one or more project_ids do not belong to this workspace"))
			return
		}
	}

	rawToken, tokenHash, err := auth.GenerateOpaqueToken("if_inv_")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var inv Invite
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO workspace_invites (id, workspace_id, email, role, project_ids, token_hash, max_uses, invited_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, workspace_id, email, role, project_ids, max_uses, use_count, invited_by, expires_at, created_at
	`, id.New(), wsID, email, role, projectIDs, tokenHash, maxUses, principal.UserID, expiresAt).Scan(
		&inv.ID, &inv.WorkspaceID, &inv.Email, &inv.Role, &inv.ProjectIDs,
		&inv.MaxUses, &inv.UseCount, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if inv.ProjectIDs == nil {
		inv.ProjectIDs = []uuid.UUID{}
	}

	inviteEmail := ""
	if inv.Email != nil {
		inviteEmail = *inv.Email
	}
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "workspace.invite.created",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "created workspace invite",
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		WorkspaceID: &wsID,
		TargetType:  "workspace_invite",
		TargetID:    inv.ID.String(),
		TargetLabel: inviteEmail,
		Details:     map[string]any{"role": inv.Role, "max_uses": inv.MaxUses},
	})
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"token":  rawToken,
		"invite": inv,
	})
}

func (h *Handler) DeleteInvite(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	inviteID, err := httpx.ParseUUIDParam(r, "inviteId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, principal.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM workspace_invites
		WHERE id = $1 AND workspace_id = $2
	`, inviteID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("invite not found"))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) PreviewInvite(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	if rawToken == "" {
		httpx.WriteError(w, httpx.NotFound("invite not found"))
		return
	}
	tokenHash := auth.HashToken(rawToken)
	if err := h.checkInviteRateLimit(r, "preview_invite", tokenHash); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var (
		wsID        uuid.UUID
		wsName      string
		wsSlug      string
		role        string
		email       *string
		projectIDs  []uuid.UUID
		inviterName string
		maxUses     *int
		useCount    int
		expiresAt   time.Time
	)
	err := h.db.QueryRow(r.Context(), `
		SELECT i.workspace_id, w.name, w.slug, i.role, i.email, i.project_ids,
		       COALESCE(NULLIF(BTRIM(u.name), ''), ''),
		       i.max_uses, i.use_count, i.expires_at
		FROM workspace_invites i
		JOIN workspaces w ON w.id = i.workspace_id
		LEFT JOIN users u ON u.id = i.invited_by
		WHERE i.token_hash = $1
	`, tokenHash).Scan(&wsID, &wsName, &wsSlug, &role, &email, &projectIDs, &inviterName, &maxUses, &useCount, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("invite not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if time.Now().After(expiresAt) {
		httpx.WriteError(w, httpx.NewError(http.StatusGone, "INVITE_EXPIRED", "this invite link has expired"))
		return
	}
	if maxUses != nil && useCount >= *maxUses {
		httpx.WriteError(w, httpx.NewError(http.StatusGone, "INVITE_EXHAUSTED", "this invite link has reached its maximum number of uses"))
		return
	}

	var projectNames []string
	if len(projectIDs) > 0 {
		pRows, pErr := h.db.Query(r.Context(), `
			SELECT name FROM projects
			WHERE workspace_id = $1 AND id = ANY($2::uuid[])
			ORDER BY name ASC
		`, wsID, projectIDs)
		if pErr != nil {
			httpx.WriteError(w, pErr)
			return
		}
		defer pRows.Close()
		for pRows.Next() {
			var pn string
			if scanErr := pRows.Scan(&pn); scanErr != nil {
				httpx.WriteError(w, scanErr)
				return
			}
			if pn = strings.TrimSpace(pn); pn != "" {
				projectNames = append(projectNames, pn)
			}
		}
		if rErr := pRows.Err(); rErr != nil {
			httpx.WriteError(w, rErr)
			return
		}
	}

	preview := buildInvitePreview(wsName, wsSlug, role, inviterName, email, projectNames, expiresAt)
	httpx.WriteJSON(w, http.StatusOK, preview)
}

func buildInvitePreview(wsName, wsSlug, role, inviterName string, email *string, projectNames []string, expiresAt time.Time) InvitePreview {
	preview := InvitePreview{
		WorkspaceName: wsName,
		WorkspaceSlug: wsSlug,
		Role:          role,
		InviterName:   strings.TrimSpace(inviterName),
		EmailRequired: email != nil,
		ExpiresAt:     expiresAt,
	}
	if len(projectNames) > 0 {
		preview.ProjectNames = projectNames
		if len(projectNames) == 1 {
			preview.TargetProjectName = projectNames[0]
		}
	}
	if email != nil {
		preview.EmailHint = maskEmail(*email)
	}
	return preview
}

const (
	defaultInviteRateLimitPerMin   int64 = 30
	defaultInviteIPRateLimitPerMin int64 = 120
	inviteRateLimitRetryAfterSecs        = 60
	minInvitePasswordLen                 = 8
	maxInvitePasswordLen                 = 128
)

func envPositiveInviteLimit(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func (h *Handler) checkInviteRateLimit(r *http.Request, action, tokenHash string) error {
	if h.redis == nil {
		return nil
	}
	ip := httpx.ClientIP(r)
	ipLimit := envPositiveInviteLimit("INFOFLOW_INVITE_IP_RATE_LIMIT_PER_MIN", defaultInviteIPRateLimitPerMin)
	if allowed, err := h.redis.AllowFixedWindow(r.Context(), "if:rl:"+action+"_ip:"+ip, ipLimit, time.Minute); err == nil && !allowed {
		return httpx.TooManyRequestsWithRetryAfter("too many requests, please try again later", inviteRateLimitRetryAfterSecs)
	}
	prefix := tokenHash
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	keyLimit := envPositiveInviteLimit("INFOFLOW_INVITE_RATE_LIMIT_PER_MIN", defaultInviteRateLimitPerMin)
	allowed, err := h.redis.AllowFixedWindow(r.Context(), "if:rl:"+action+":"+ip+":"+prefix, keyLimit, time.Minute)
	if err != nil {
		return nil
	}
	if !allowed {
		return httpx.TooManyRequestsWithRetryAfter("too many requests, please try again later", inviteRateLimitRetryAfterSecs)
	}
	return nil
}

func validateInvitePassword(pw string) error {
	if len(pw) < minInvitePasswordLen || len(pw) > maxInvitePasswordLen {
		return httpx.BadRequest("INVALID_PASSWORD", "password must be between 8 and 128 characters")
	}
	return nil
}

func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	if rawToken == "" {
		httpx.WriteError(w, httpx.NotFound("invite not found"))
		return
	}
	tokenHash := auth.HashToken(rawToken)
	if err := h.checkInviteRateLimit(r, "accept_invite", tokenHash); err != nil {
		httpx.WriteError(w, err)
		return
	}

	principal, authenticated := auth.PrincipalFromContext(r.Context())

	var req struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if r.Body != nil && r.Body != http.NoBody {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		_ = r.Body.Close()
		if err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_JSON", "failed to read request body"))
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error()))
				return
			}
			if dec.More() {
				httpx.WriteError(w, httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object"))
				return
			}
		} else if !authenticated {
			httpx.WriteError(w, httpx.BadRequest("INVALID_JSON", "request body is required"))
			return
		}
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var (
		invID      uuid.UUID
		wsID       uuid.UUID
		wsName     string
		wsSlug     string
		invEmail   *string
		invRole    string
		projectIDs []uuid.UUID
		maxUses    *int
		useCount   int
		expiresAt  time.Time
	)
	err = tx.QueryRow(r.Context(), `
		SELECT i.id, i.workspace_id, i.email, i.role, i.project_ids, i.max_uses, i.use_count, i.expires_at,
		       w.name, w.slug
		FROM workspace_invites i
		JOIN workspaces w ON w.id = i.workspace_id
		WHERE i.token_hash = $1
		FOR UPDATE OF i
	`, tokenHash).Scan(
		&invID, &wsID, &invEmail, &invRole, &projectIDs, &maxUses, &useCount, &expiresAt, &wsName, &wsSlug,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("invite not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if time.Now().After(expiresAt) {
		httpx.WriteError(w, httpx.NewError(http.StatusGone, "INVITE_EXPIRED", "this invite link has expired"))
		return
	}
	if maxUses != nil && useCount >= *maxUses {
		httpx.WriteError(w, httpx.NewError(http.StatusGone, "INVITE_EXHAUSTED", "this invite link has reached its maximum number of uses"))
		return
	}

	var user AcceptedUser
	if authenticated {
		var isActive bool
		var avBackend, avBucket, avKey, avCT string
		err = tx.QueryRow(r.Context(), `
			SELECT id, email, name, avatar_color,
			       avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
			       is_active
			FROM users
			WHERE id = $1
		`, principal.UserID).Scan(&user.ID, &user.Email, &user.Name, &user.AvatarColor, &avBackend, &avBucket, &avKey, &avCT, &isActive)
		if err != nil {
			httpx.WriteError(w, httpx.Unauthorized("account not found"))
			return
		}
		user.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)
		if !isActive {
			httpx.WriteError(w, httpx.Forbidden("ACCOUNT_DISABLED", "account is disabled"))
			return
		}
		if invEmail != nil && !strings.EqualFold(*invEmail, user.Email) {
			httpx.WriteError(w, httpx.Forbidden("INVITE_EMAIL_MISMATCH", "this invite is bound to a different email address"))
			return
		}
	} else {
		name := strings.TrimSpace(req.Name)
		email := strings.ToLower(strings.TrimSpace(req.Email))
		if name == "" || utf8.RuneCountInString(name) > 120 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 120 characters"))
			return
		}
		if !isValidEmail(email) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_EMAIL", "a valid email address is required"))
			return
		}
		if invEmail != nil && !strings.EqualFold(*invEmail, email) {
			httpx.WriteError(w, httpx.Forbidden("INVITE_EMAIL_MISMATCH", "this invite is bound to a different email address"))
			return
		}
		if err := validateInvitePassword(req.Password); err != nil {
			httpx.WriteError(w, err)
			return
		}

		var exists bool
		if err := tx.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM users WHERE LOWER(email) = LOWER($1))", email).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if exists {
			httpx.WriteError(w, httpx.Conflict("ACCOUNT_EXISTS", "an account with this email already exists; please log in first"))
			return
		}

		pwHash, err := auth.HashPassword(req.Password)
		if err != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PASSWORD", err.Error()))
			return
		}

		userID := id.New()
		avatarColor := avatarPalette[int(userID[len(userID)-1])%len(avatarPalette)]
		err = tx.QueryRow(r.Context(), `
			INSERT INTO users (id, email, name, password_hash, avatar_color)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, email, name, avatar_color
		`, userID, email, name, pwHash, avatarColor).Scan(&user.ID, &user.Email, &user.Name, &user.AvatarColor)
		if err != nil {
			if isUniqueViolation(err) {
				httpx.WriteError(w, httpx.Conflict("ACCOUNT_EXISTS", "an account with this email already exists; please log in first"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	}

	if _, err := tx.Exec(r.Context(), `
		UPDATE workspace_invites
		SET use_count = use_count + 1
		WHERE id = $1
	`, invID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var prevRole string
	if err := tx.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
		FOR UPDATE
	`, wsID, user.ID).Scan(&prevRole); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteError(w, err)
		return
	}

	var effectiveRole string
	err = tx.QueryRow(r.Context(), `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE
		SET role = CASE
			WHEN (CASE workspace_members.role WHEN 'owner' THEN 4 WHEN 'admin' THEN 3 WHEN 'member' THEN 2 WHEN 'guest' THEN 1 ELSE 0 END)
			   >= (CASE EXCLUDED.role        WHEN 'owner' THEN 4 WHEN 'admin' THEN 3 WHEN 'member' THEN 2 WHEN 'guest' THEN 1 ELSE 0 END)
			THEN workspace_members.role
			ELSE EXCLUDED.role
		END
		RETURNING role
	`, wsID, user.ID, invRole).Scan(&effectiveRole)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if len(projectIDs) > 0 {
		projRole := auth.ProjectRoleMember
		if effectiveRole == auth.RoleGuest {
			projRole = auth.ProjectRoleViewer
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO project_members (project_id, user_id, role)
			SELECT p.id, $2, $3
			FROM projects p
			WHERE p.workspace_id = $1 AND p.id = ANY($4)
			ON CONFLICT (project_id, user_id) DO NOTHING
		`, wsID, user.ID, projRole, projectIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if err := reconcileProjectRoles(r.Context(), tx, wsID, user.ID, prevRole, effectiveRole); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	resp := AcceptInviteResponse{
		WorkspaceID:   wsID,
		WorkspaceName: wsName,
		WorkspaceSlug: wsSlug,
		Role:          effectiveRole,
		User:          user,
	}

	if !authenticated {
		rawSess, _, err := h.sessions.Create(r.Context(), user.ID, user.Email, user.Name)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		auth.SetSessionCookie(w, rawSess, h.cookieCfg)
		if strings.EqualFold(r.Header.Get("X-Auth-Mode"), "bearer") {
			resp.Token = rawSess
		}
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "member.joined",
		WorkspaceID: wsID,
		EntityID:    &user.ID,
	})

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "workspace.invite.accepted",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "accepted workspace invite",
		ActorUserID: &user.ID,
		ActorEmail:  user.Email,
		ActorName:   user.Name,
		WorkspaceID: &wsID,
		TargetType:  "workspace",
		TargetID:    wsID.String(),
	})
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type ownerReassignTx interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// reconcileProjectRoles keeps project_members consistent with guest/member workspace role transitions:
// guest -> non-guest upgrades stale read-only viewer rows to member, and
// non-guest -> guest downgrades any stale member/admin project roles to viewer.
func reconcileProjectRoles(ctx context.Context, tx ownerReassignTx, wsID, userID uuid.UUID, oldRole, newRole string) error {
	switch {
	case oldRole == auth.RoleGuest && newRole != auth.RoleGuest && newRole != "":
		_, err := tx.Exec(ctx, `
			UPDATE project_members pm
			SET role = $3
			FROM projects p
			WHERE pm.project_id = p.id AND p.workspace_id = $1
			  AND pm.user_id = $2 AND pm.role = $4
		`, wsID, userID, auth.ProjectRoleMember, auth.ProjectRoleViewer)
		return err
	case oldRole != auth.RoleGuest && oldRole != "" && newRole == auth.RoleGuest:
		_, err := tx.Exec(ctx, `
			UPDATE project_members pm
			SET role = $3
			FROM projects p
			WHERE pm.project_id = p.id AND p.workspace_id = $1
			  AND pm.user_id = $2 AND pm.role <> $3
		`, wsID, userID, auth.ProjectRoleViewer)
		return err
	}
	return nil
}

// lockRemainingOwners locks all owner rows for wsID in deterministic order (earliest owner first)
// and returns the user IDs of remaining owners excluding departingOwnerID.
func lockRemainingOwners(ctx context.Context, tx ownerReassignTx, wsID, departingOwnerID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		SELECT user_id FROM workspace_members
		WHERE workspace_id = $1 AND role = $2
		ORDER BY joined_at ASC, user_id ASC
		FOR UPDATE
	`, wsID, auth.RoleOwner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var remaining []uuid.UUID
	for rows.Next() {
		var uid uuid.UUID
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		if uid != departingOwnerID {
			remaining = append(remaining, uid)
		}
	}
	return remaining, rows.Err()
}

// reassignWorkspaceOwnerIfNeeded updates workspaces.owner_id to replacementOwnerID when
// workspaces.owner_id currently points to departingOwnerID.
func reassignWorkspaceOwnerIfNeeded(ctx context.Context, tx ownerReassignTx, wsID, departingOwnerID, replacementOwnerID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE workspaces
		SET owner_id = $3, updated_at = NOW()
		WHERE id = $1 AND owner_id = $2
	`, wsID, departingOwnerID, replacementOwnerID)
	return err
}

func isValidWorkspaceRole(role string) bool {
	switch role {
	case auth.RoleOwner, auth.RoleAdmin, auth.RoleMember, auth.RoleGuest:
		return true
	default:
		return false
	}
}

func isValidSlug(s string) bool {
	return len(s) >= 2 && len(s) <= 64 && slugRe.MatchString(s)
}

func generateSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugCharRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	if len(s) < 2 {
		if s == "" {
			return "ws-" + randomHex(3)
		}
		return s + "-" + randomHex(2)
	}
	return s
}

func isValidEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	dot := strings.IndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1
}

func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return "***"
	}
	return local[:1] + "***@" + domain
}

func dedupeUUIDs(in []uuid.UUID) []uuid.UUID {
	if len(in) == 0 {
		return []uuid.UUID{}
	}
	seen := make(map[uuid.UUID]struct{}, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, u := range in {
		if u == uuid.Nil {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
