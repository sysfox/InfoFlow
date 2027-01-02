package authmod

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	setupAdvisoryLockID int64 = 9823746123

	defaultWorkspaceName = "My Workspace"
	defaultWorkspaceSlug = "my-workspace"
	defaultProjectName   = "General"
	defaultProjectIdent  = "GEN"

	defaultAuthRateLimitPerMin   int64 = 10
	defaultAuthIPRateLimitPerMin int64 = 60
	authRateLimitRetryAfterSecs        = 60
	maxEmailLen                        = 254
	maxNameRunes                       = 120
	maxWorkspaceRunes                  = 100
	minPasswordLen                     = 8
	maxPasswordLen                     = 128
	minSlugLen                         = 2
	maxSlugLen                         = 63

	// dummyPasswordHash matches auth.HashPassword's Argon2id parameters (m=32768,t=2,p=2,keyLen=32)
	// so Login executes constant-cost KDF work even when the requested email does not exist.
	dummyPasswordHash = "$argon2id$v=19$m=32768,t=2,p=2$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

var (
	avatarPalette = []string{
		"#3f76ff",
		"#6366f1",
		"#8b5cf6",
		"#ec4899",
		"#ef4444",
		"#f97316",
		"#eab308",
		"#10b981",
		"#14b8a6",
		"#06b6d4",
		"#0ea5e9",
	}

	hexColorRe    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	slugRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)
	nonSlugCharRe = regexp.MustCompile(`[^a-z0-9]+`)
)

type seedState struct {
	Name      string
	Group     string
	Color     string
	Position  string
	IsDefault bool
}

var defaultSeedStates = []seedState{
	{Name: "Backlog", Group: "backlog", Color: "#64748b", Position: "a0", IsDefault: false},
	{Name: "Todo", Group: "unstarted", Color: "#3f76ff", Position: "b0", IsDefault: true},
	{Name: "In Progress", Group: "started", Color: "#f59e0b", Position: "c0", IsDefault: false},
	{Name: "Done", Group: "completed", Color: "#10b981", Position: "d0", IsDefault: false},
	{Name: "Cancelled", Group: "cancelled", Color: "#ef4444", Position: "e0", IsDefault: false},
}

// Handler serves authentication, initial instance setup, and current-user profile endpoints.
type Handler struct {
	db                *db.Manager
	redis             *redisx.Client
	sessions          *auth.SessionStore
	cookieCfg         auth.CookieConfig
	allowRegistration bool
	svc               storage.Service
	signingSecret     string
	rateLimitPerMin   int64
	ipRateLimitPerMin int64
	allowedOrigins    []string
}

// WithAllowedOrigins configures allowed cross-origin values for auth mutation Origin checks.
func (h *Handler) WithAllowedOrigins(origins []string) *Handler {
	h.allowedOrigins = origins
	return h
}

func (h *Handler) checkOrigin(r *http.Request) error {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return nil
	}
	if !httpx.IsSameOriginOrAllowedRequest(r, origin, h.allowedOrigins, h.cookieCfg.Secure) {
		return httpx.Forbidden("INVALID_ORIGIN", "cross-origin auth request rejected")
	}
	return nil
}

// NewHandler constructs an auth module Handler.
func NewHandler(db *db.Manager, redis *redisx.Client, sessions *auth.SessionStore, cookieCfg auth.CookieConfig, allowRegistration bool) *Handler {
	return &Handler{
		db:                db,
		redis:             redis,
		sessions:          sessions,
		cookieCfg:         cookieCfg,
		allowRegistration: allowRegistration,
		rateLimitPerMin:   envPositiveInt64("INFOFLOW_AUTH_RATE_LIMIT_PER_MIN", defaultAuthRateLimitPerMin),
		ipRateLimitPerMin: envPositiveInt64("INFOFLOW_AUTH_IP_RATE_LIMIT_PER_MIN", defaultAuthIPRateLimitPerMin),
	}
}

// WithStorageService attaches the unified storage.Service and registers the "avatars" UsageProvider.
func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	if svc != nil {
		svc.RegisterUsageProvider(avatarUsageProvider{db: h.db})
	}
	return h
}

// WithSigningSecret sets the HMAC signing secret used for local avatar URLs.
func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

// User is the public representation of an InfoFlow user account.
type User struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	Name          string    `json:"name"`
	AvatarColor   string    `json:"avatar_color"`
	AvatarURL     string    `json:"avatar_url"`
	IsActive      bool      `json:"is_active"`
	IsSystemAdmin bool      `json:"is_system_admin"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Workspace is the summary representation of a workspace returned by Setup.
type Workspace struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	OwnerID     uuid.UUID `json:"owner_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type authResponse struct {
	User      User       `json:"user"`
	Workspace *Workspace `json:"workspace,omitempty"`
	Token     string     `json:"token,omitempty"`
}

type messageResponse struct {
	Message string `json:"message"`
	Token   string `json:"token,omitempty"`
}

type setupRequest struct {
	Email             string `json:"email"`
	Name              string `json:"name"`
	Password          string `json:"password"`
	WorkspaceName     string `json:"workspace_name"`
	WorkspaceSlug     string `json:"workspace_slug"`
	ProjectName       string `json:"project_name"`
	ProjectIdentifier string `json:"project_identifier"`
}

func prefersChinese(acceptLang string) bool {
	first := strings.TrimSpace(strings.Split(acceptLang, ",")[0])
	return strings.HasPrefix(strings.ToLower(first), "zh")
}

func resolveSetupDefaults(req setupRequest, acceptLang string) (wsName, projName, projIdent string) {
	zh := prefersChinese(acceptLang)
	wsName = strings.TrimSpace(req.WorkspaceName)
	if wsName == "" {
		if zh {
			wsName = "我的工作区"
		} else {
			wsName = defaultWorkspaceName
		}
	}
	projName = strings.TrimSpace(req.ProjectName)
	if projName == "" {
		if zh {
			projName = "常规"
		} else {
			projName = defaultProjectName
		}
	}
	projIdent = strings.ToUpper(strings.TrimSpace(req.ProjectIdentifier))
	if projIdent == "" {
		projIdent = defaultProjectIdent
	}
	return wsName, projName, projIdent
}

type registerRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type updateMeRequest struct {
	Name        *string `json:"name"`
	AvatarColor *string `json:"avatar_color"`
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// Setup performs first-run initialization: creates the owner account, default workspace,
// default General (GEN) project with 5 seeded workflow states, and issues a session.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	if err := h.checkOrigin(r); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkRateLimit(r, "setup"); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}

	ctx := r.Context()
	// Fast pre-check before JSON decoding or 32 MiB Argon2id hashing to prevent unauthenticated
	// CPU/memory DoS against already-initialized instances.
	var alreadyInitialized bool
	if err := h.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&alreadyInitialized); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if alreadyInitialized {
		httpx.WriteError(w, httpx.Conflict("ALREADY_INITIALIZED", "instance has already been initialized"))
		return
	}

	var req setupRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	email, err := normalizeEmail(req.Email)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	name, err := normalizeName(req.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validatePassword(req.Password); err != nil {
		httpx.WriteError(w, err)
		return
	}

	wsName, projName, projIdent := resolveSetupDefaults(req, r.Header.Get("Accept-Language"))
	if utf8.RuneCountInString(wsName) > maxWorkspaceRunes {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "workspace_name must be at most 100 characters"))
		return
	}
	if utf8.RuneCountInString(projName) > maxWorkspaceRunes {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "project_name must be at most 100 characters"))
		return
	}

	var wsSlug string
	if strings.TrimSpace(req.WorkspaceSlug) != "" {
		wsSlug, err = validateSlug(req.WorkspaceSlug)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	} else {
		wsSlug = slugify(wsName)
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	avatarColor := randomAvatarColor()

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", setupAdvisoryLockID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var userCount int64
	if err := tx.QueryRow(ctx, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if userCount > 0 {
		httpx.WriteError(w, httpx.Conflict("ALREADY_INITIALIZED", "instance has already been initialized"))
		return
	}

	var (
		user      User
		avBackend string
		avBucket  string
		avKey     string
		avCT      string
	)
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, email, name, password_hash, avatar_color, is_system_admin)
		VALUES ($1, $2, $3, $4, $5, TRUE)
		RETURNING id, email, name, avatar_color, is_active, is_system_admin,
		          avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		          created_at, updated_at
	`, id.New(), email, name, passwordHash, avatarColor).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, mapUniqueError(err))
		return
	}
	user.AvatarURL = storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)

	var ws Workspace
	err = tx.QueryRow(ctx, `
		INSERT INTO workspaces (id, name, slug, owner_id)
		VALUES ($1, $2, $3, $4)
		RETURNING id, name, slug, description, owner_id, created_at, updated_at
	`, id.New(), wsName, wsSlug, user.ID).Scan(
		&ws.ID, &ws.Name, &ws.Slug, &ws.Description,
		&ws.OwnerID, &ws.CreatedAt, &ws.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, mapUniqueError(err))
		return
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, $3)
	`, ws.ID, user.ID, auth.RoleOwner); err != nil {
		httpx.WriteError(w, err)
		return
	}

	projID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO projects (id, workspace_id, name, identifier, description, icon, is_private, is_archived, created_by)
		VALUES ($1, $2, $3, $4, '', 'folder', FALSE, FALSE, $5)
	`, projID, ws.ID, projName, projIdent, user.ID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	for _, st := range defaultSeedStates {
		if _, err := tx.Exec(ctx, `
			INSERT INTO states (id, project_id, name, color, state_group, position, is_default)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, id.New(), projID, st.Name, st.Color, st.Group, st.Position, st.IsDefault); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawToken, _, err := h.sessions.Create(ctx, user.ID, user.Email, user.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	auth.SetSessionCookie(w, rawToken, h.cookieCfg)

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryAuth,
		Action:      "auth.setup",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "initialized instance admin account",
		ActorUserID: &user.ID,
		ActorEmail:  user.Email,
		ActorName:   user.Name,
		WorkspaceID: &ws.ID,
		TargetType:  "user",
		TargetID:    user.ID.String(),
		TargetLabel: user.Email,
	})
	resp := authResponse{
		User:      user,
		Workspace: &ws,
	}
	if wantsBearerToken(r) {
		resp.Token = rawToken
	}
	httpx.WriteJSON(w, http.StatusCreated, resp)
}

// Register creates a new user account when open registration is enabled.
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	if err := h.checkOrigin(r); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !h.allowRegistration {
		httpx.WriteError(w, httpx.Forbidden("REGISTRATION_DISABLED", "public registration is disabled"))
		return
	}

	if err := h.checkRateLimit(r, "register"); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}

	ctx := r.Context()
	var initialized bool
	if err := h.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&initialized); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !initialized {
		httpx.WriteError(w, httpx.Conflict("NOT_INITIALIZED", "instance has not been initialized yet"))
		return
	}

	var req registerRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	email, err := normalizeEmail(req.Email)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	name, err := normalizeName(req.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validatePassword(req.Password); err != nil {
		httpx.WriteError(w, err)
		return
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock_shared($1)", setupAdvisoryLockID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&initialized); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !initialized {
		httpx.WriteError(w, httpx.Conflict("NOT_INITIALIZED", "instance has not been initialized yet"))
		return
	}

	var (
		user      User
		avBackend string
		avBucket  string
		avKey     string
		avCT      string
	)
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, email, name, password_hash, avatar_color)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, email, name, avatar_color, is_active, is_system_admin,
		          avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		          created_at, updated_at
	`, id.New(), email, name, passwordHash, randomAvatarColor()).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, mapUniqueError(err))
		return
	}
	user.AvatarURL = storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawToken, _, err := h.sessions.Create(ctx, user.ID, user.Email, user.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	auth.SetSessionCookie(w, rawToken, h.cookieCfg)

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryAuth,
		Action:      "auth.register",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "registered user account",
		ActorUserID: &user.ID,
		ActorEmail:  user.Email,
		ActorName:   user.Name,
		TargetType:  "user",
		TargetID:    user.ID.String(),
		TargetLabel: user.Email,
	})
	resp := authResponse{User: user}
	if wantsBearerToken(r) {
		resp.Token = rawToken
	}
	httpx.WriteJSON(w, http.StatusCreated, resp)
}

// Login authenticates an existing user by email and password and issues a session.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	if err := h.checkOrigin(r); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.checkIPRateLimit(r, "login_ip"); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}

	var req loginRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "email and password are required"))
		return
	}

	if len(req.Password) > maxPasswordLen {
		_ = auth.VerifyPassword(dummyPasswordHash, "oversized-password-rejected")
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:      sysaudit.LevelSecurity,
			Category:   sysaudit.CategoryAuth,
			Action:     "auth.login.failed",
			Outcome:    sysaudit.OutcomeFailure,
			Message:    "login failed: invalid credentials",
			ActorEmail: email,
			HTTPStatus: sysaudit.IntPtr(http.StatusUnauthorized),
		})
		httpx.WriteError(w, httpx.Unauthorized("invalid email or password"))
		return
	}

	if err := h.checkRateLimitKey(r, "login:"+httpx.ClientIP(r)+":"+hashRateLimitToken(email)); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}

	var (
		user         User
		passwordHash string
		avBackend    string
		avBucket     string
		avKey        string
		avCT         string
	)
	err := h.db.QueryRow(r.Context(), `
		SELECT id, email, name, password_hash, avatar_color, is_active, is_system_admin,
		       avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		       created_at, updated_at
		FROM users
		WHERE LOWER(email) = $1
	`, email).Scan(
		&user.ID, &user.Email, &user.Name, &passwordHash,
		&user.AvatarColor, &user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Execute dummy Argon2id verification to equalize response timing and prevent email enumeration.
			_ = auth.VerifyPassword(dummyPasswordHash, req.Password)
			sysaudit.RecordFromRequest(r, sysaudit.Event{
				Level:      sysaudit.LevelSecurity,
				Category:   sysaudit.CategoryAuth,
				Action:     "auth.login.failed",
				Outcome:    sysaudit.OutcomeFailure,
				Message:    "login failed: invalid credentials",
				ActorEmail: email,
				HTTPStatus: sysaudit.IntPtr(http.StatusUnauthorized),
			})
			httpx.WriteError(w, httpx.Unauthorized("invalid email or password"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if !auth.VerifyPassword(passwordHash, req.Password) {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelSecurity,
			Category:    sysaudit.CategoryAuth,
			Action:      "auth.login.failed",
			Outcome:     sysaudit.OutcomeFailure,
			Message:     "login failed: invalid credentials",
			ActorUserID: &user.ID,
			ActorEmail:  user.Email,
			ActorName:   user.Name,
			HTTPStatus:  sysaudit.IntPtr(http.StatusUnauthorized),
		})
		httpx.WriteError(w, httpx.Unauthorized("invalid email or password"))
		return
	}
	if !user.IsActive {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelSecurity,
			Category:    sysaudit.CategoryAuth,
			Action:      "auth.login.failed",
			Outcome:     sysaudit.OutcomeDenied,
			Message:     "login denied: account is disabled",
			ActorUserID: &user.ID,
			ActorEmail:  user.Email,
			ActorName:   user.Name,
			HTTPStatus:  sysaudit.IntPtr(http.StatusUnauthorized),
		})
		httpx.WriteError(w, httpx.Unauthorized("account is disabled"))
		return
	}
	user.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)

	rawToken, _, err := h.sessions.Create(r.Context(), user.ID, user.Email, user.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	auth.SetSessionCookie(w, rawToken, h.cookieCfg)

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryAuth,
		Action:      "auth.login.succeeded",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "user signed in",
		ActorUserID: &user.ID,
		ActorEmail:  user.Email,
		ActorName:   user.Name,
		TargetType:  "user",
		TargetID:    user.ID.String(),
		TargetLabel: user.Email,
	})
	resp := authResponse{User: user}
	if wantsBearerToken(r) {
		resp.Token = rawToken
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// Logout revokes the current Redis session if present and clears the session cookie.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if p, ok := auth.PrincipalFromContext(ctx); ok && p.SessionHash != "" {
		_ = h.sessions.Revoke(ctx, p.UserID, p.SessionHash)
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelInfo,
			Category:    sysaudit.CategoryAuth,
			Action:      "auth.logout",
			Outcome:     sysaudit.OutcomeSuccess,
			Message:     "user signed out",
			ActorUserID: &p.UserID,
			ActorEmail:  p.Email,
			ActorName:   p.Name,
		})
	} else if hash := extractSessionHash(r); hash != "" {
		var userID uuid.UUID
		if data, err := h.sessions.Get(ctx, hash); err == nil {
			userID = data.UserID
		}
		_ = h.sessions.Revoke(ctx, userID, hash)
	}
	auth.ClearSessionCookie(w, h.cookieCfg)
	w.WriteHeader(http.StatusNoContent)
}

// Me returns the authenticated user's profile.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}

	var (
		user      User
		avBackend string
		avBucket  string
		avKey     string
		avCT      string
	)
	err := h.db.QueryRow(r.Context(), `
		SELECT id, email, name, avatar_color, is_active, is_system_admin,
		       avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		       created_at, updated_at
		FROM users
		WHERE id = $1
	`, p.UserID).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !user.IsActive {
		httpx.WriteError(w, httpx.Unauthorized("account is disabled"))
		return
	}
	user.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)
	httpx.WriteJSON(w, http.StatusOK, user)
}

// UpdateMe updates the authenticated user's name and/or avatar_color.
func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}

	var req updateMeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Name == nil && req.AvatarColor == nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "at least one of name or avatar_color must be provided"))
		return
	}

	var name *string
	if req.Name != nil {
		n, err := normalizeName(*req.Name)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		name = &n
	}

	var avatarColor *string
	if req.AvatarColor != nil {
		c, err := validateAvatarColor(*req.AvatarColor)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		avatarColor = &c
	}

	var (
		user      User
		avBackend string
		avBucket  string
		avKey     string
		avCT      string
	)
	err := h.db.QueryRow(r.Context(), `
		UPDATE users
		SET name = COALESCE($2, name),
		    avatar_color = COALESCE($3, avatar_color),
		    updated_at = NOW()
		WHERE id = $1 AND is_active = TRUE
		RETURNING id, email, name, avatar_color, is_active, is_system_admin,
		          avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		          created_at, updated_at
	`, p.UserID, name, avatarColor).Scan(
		&user.ID, &user.Email, &user.Name, &user.AvatarColor,
		&user.IsActive, &user.IsSystemAdmin,
		&avBackend, &avBucket, &avKey, &avCT,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account is disabled or not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	user.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.svc, h.signingSecret, user.ID, avBackend, avBucket, avKey, avCT)
	httpx.WriteJSON(w, http.StatusOK, user)
}

// ChangePassword verifies the current password, updates the password hash,
// revokes all existing sessions for the user, and issues a fresh session.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}
	if err := h.checkRateLimit(r, "change_password"); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}
	if err := h.checkRateLimitKey(r, "change_password_user:"+p.UserID.String()); err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}

	var req changePasswordRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.CurrentPassword == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "current_password is required"))
		return
	}
	if len(req.CurrentPassword) > maxPasswordLen {
		httpx.WriteError(w, httpx.Unauthorized("current password is incorrect"))
		return
	}
	if err := validatePassword(req.NewPassword); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var email, name, passwordHash string
	var isActive bool
	err := h.db.QueryRow(r.Context(), `
		SELECT email, name, password_hash, is_active
		FROM users
		WHERE id = $1
	`, p.UserID).Scan(&email, &name, &passwordHash, &isActive)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !isActive {
		httpx.WriteError(w, httpx.Unauthorized("account is disabled"))
		return
	}
	if !auth.VerifyPassword(passwordHash, req.CurrentPassword) {
		sysaudit.RecordFromRequest(r, sysaudit.Event{
			Level:       sysaudit.LevelSecurity,
			Category:    sysaudit.CategoryAuth,
			Action:      "auth.password.change_failed",
			Outcome:     sysaudit.OutcomeFailure,
			Message:     "password change failed: incorrect current password",
			ActorUserID: &p.UserID,
			ActorEmail:  email,
			ActorName:   name,
			HTTPStatus:  sysaudit.IntPtr(http.StatusBadRequest),
		})
		httpx.WriteError(w, httpx.BadRequest("INVALID_CURRENT_PASSWORD", "current password is incorrect"))
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	if _, err := h.db.Exec(r.Context(), `
		UPDATE users SET password_hash = $2, updated_at = NOW() WHERE id = $1
	`, p.UserID, newHash); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := h.sessions.RevokeAll(r.Context(), p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawToken, _, err := h.sessions.Create(r.Context(), p.UserID, email, name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	auth.SetSessionCookie(w, rawToken, h.cookieCfg)

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryAuth,
		Action:      "auth.password.changed",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "user changed password and revoked old sessions",
		ActorUserID: &p.UserID,
		ActorEmail:  email,
		ActorName:   name,
		TargetType:  "user",
		TargetID:    p.UserID.String(),
		TargetLabel: email,
	})
	resp := messageResponse{Message: "password updated"}
	if wantsBearerToken(r) {
		resp.Token = rawToken
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func envPositiveInt64(key string, fallback int64) int64 {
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

func hashRateLimitToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:6])
}

func (h *Handler) effectiveRateLimit() int64 {
	if h.rateLimitPerMin > 0 {
		return h.rateLimitPerMin
	}
	return defaultAuthRateLimitPerMin
}

func (h *Handler) effectiveIPRateLimit() int64 {
	if h.ipRateLimitPerMin > 0 {
		return h.ipRateLimitPerMin
	}
	return defaultAuthIPRateLimitPerMin
}

func (h *Handler) checkRateLimit(r *http.Request, action string) error {
	return h.checkRateLimitKey(r, action+":"+httpx.ClientIP(r))
}

func (h *Handler) checkIPRateLimit(r *http.Request, action string) error {
	return h.checkRateLimitKeyLimit(r, action+":"+httpx.ClientIP(r), h.effectiveIPRateLimit())
}

func (h *Handler) checkRateLimitKey(r *http.Request, suffix string) error {
	return h.checkRateLimitKeyLimit(r, suffix, h.effectiveRateLimit())
}

func (h *Handler) checkRateLimitKeyLimit(r *http.Request, suffix string, limit int64) error {
	if h.redis == nil || limit <= 0 {
		return nil
	}
	key := "if:rl:" + suffix
	allowed, err := h.redis.AllowFixedWindow(r.Context(), key, limit, time.Minute)
	if err != nil {
		// AllowFixedWindow falls back to in-memory on Redis outages; fail open only on unexpected errors.
		return nil
	}
	if !allowed {
		return httpx.TooManyRequestsWithRetryAfter("too many requests, please try again later", authRateLimitRetryAfterSecs)
	}
	return nil
}

func wantsBearerToken(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Auth-Mode")), "bearer")
}

func extractSessionHash(r *http.Request) string {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		raw := strings.TrimSpace(authz[7:])
		if raw != "" && !strings.HasPrefix(raw, auth.PATPrefix) {
			return auth.HashToken(raw)
		}
	}
	if c, err := r.Cookie(auth.CookieName); err == nil && c.Value != "" {
		return auth.HashToken(c.Value)
	}
	return ""
}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > maxEmailLen || strings.ContainsAny(email, " \t\r\n") {
		return "", httpx.BadRequest("VALIDATION_ERROR", "a valid email address is required")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", httpx.BadRequest("VALIDATION_ERROR", "a valid email address is required")
	}
	return email, nil
}

func normalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", httpx.BadRequest("VALIDATION_ERROR", "name is required")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", httpx.BadRequest("VALIDATION_ERROR", "name must be at most 120 characters")
	}
	return name, nil
}

func validatePassword(raw string) error {
	if len(raw) < minPasswordLen {
		return httpx.BadRequest("VALIDATION_ERROR", "password must be at least 8 characters")
	}
	if len(raw) > maxPasswordLen {
		return httpx.BadRequest("VALIDATION_ERROR", "password must be at most 128 characters")
	}
	return nil
}

func validateAvatarColor(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if !hexColorRe.MatchString(c) {
		return "", httpx.BadRequest("VALIDATION_ERROR", "avatar_color must be a 6-digit hex color (e.g. #3f76ff)")
	}
	return c, nil
}

func validateSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if len(slug) < minSlugLen || len(slug) > maxSlugLen || !slugRe.MatchString(slug) {
		return "", httpx.BadRequest("VALIDATION_ERROR", "workspace_slug must be 2-63 lowercase alphanumeric characters or hyphens")
	}
	return slug, nil
}

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugCharRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > maxSlugLen {
		s = strings.TrimRight(s[:maxSlugLen], "-")
	}
	if len(s) < minSlugLen {
		return defaultWorkspaceSlug
	}
	return s
}

func randomAvatarColor() string {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(avatarPalette))))
	if err != nil {
		return avatarPalette[0]
	}
	return avatarPalette[n.Int64()]
}

func mapUniqueError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "idx_users_email_lower":
			return httpx.Conflict("EMAIL_TAKEN", "an account with this email already exists")
		case "idx_workspaces_slug_lower":
			return httpx.Conflict("WORKSPACE_SLUG_TAKEN", "a workspace with this slug already exists")
		default:
			return httpx.Conflict("CONFLICT", "resource already exists")
		}
	}
	return err
}
