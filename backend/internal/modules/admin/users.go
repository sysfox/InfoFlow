package admin

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	minStrongPasswordLen = 12
	maxStrongPasswordLen = 128
	maxAdminEmailLen     = 254
	maxAdminNameRunes    = 120
)

var adminAvatarPalette = []string{
	"#3f76ff", "#6366f1", "#8b5cf6", "#ec4899", "#ef4444",
	"#f97316", "#eab308", "#10b981", "#14b8a6", "#06b6d4", "#0ea5e9",
}

// AdminUserDTO is the safe public representation of an account in admin user management.
// password_hash is never exposed.
type AdminUserDTO struct {
	ID             uuid.UUID `json:"id"`
	Email          string    `json:"email"`
	Name           string    `json:"name"`
	AvatarColor    string    `json:"avatar_color"`
	AvatarURL      string    `json:"avatar_url"`
	IsActive       bool      `json:"is_active"`
	IsSystemAdmin  bool      `json:"is_system_admin"`
	WorkspaceCount int64     `json:"workspace_count"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ValidateStrongPassword enforces strong password rules for admin-created accounts and
// admin-assisted password resets: 12-128 chars, uppercase, lowercase, digit, special char.
func ValidateStrongPassword(pw string) error {
	if strings.ContainsRune(pw, '\x00') {
		return httpx.BadRequest("WEAK_PASSWORD", "password contains invalid characters")
	}
	if utf8.RuneCountInString(pw) < minStrongPasswordLen {
		return httpx.BadRequest("WEAK_PASSWORD", "password must be at least 12 characters")
	}
	if len(pw) > maxStrongPasswordLen {
		return httpx.BadRequest("WEAK_PASSWORD", "password must be at most 128 bytes")
	}
	var hasUpper, hasLower, hasDigit, hasSpecial bool
	for _, r := range pw {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		case !unicode.IsSpace(r):
			hasSpecial = true
		}
	}
	if !hasUpper || !hasLower || !hasDigit || !hasSpecial {
		return httpx.BadRequest("WEAK_PASSWORD", "password must include uppercase, lowercase, number, and special character")
	}
	return nil
}

func requireAdminSession(r *http.Request) (auth.Principal, error) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		return auth.Principal{}, httpx.Unauthorized("authentication required")
	}
	if p.AuthKind != auth.AuthCookie {
		return auth.Principal{}, httpx.Forbidden("SESSION_REQUIRED", "this action requires an interactive session, not an API token")
	}
	return p, nil
}

func escapeILIKEAdmin(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func normalizeAdminEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > maxAdminEmailLen || strings.ContainsAny(email, " \t\r\n") {
		return "", httpx.BadRequest("VALIDATION_ERROR", "a valid email address is required")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", httpx.BadRequest("VALIDATION_ERROR", "a valid email address is required")
	}
	return email, nil
}

func normalizeAdminName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", httpx.BadRequest("VALIDATION_ERROR", "name is required")
	}
	if utf8.RuneCountInString(name) > maxAdminNameRunes {
		return "", httpx.BadRequest("VALIDATION_ERROR", "name must be at most 120 characters")
	}
	return name, nil
}

func randomAdminAvatarColor() string {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(adminAvatarPalette))))
	if err != nil {
		return adminAvatarPalette[0]
	}
	return adminAvatarPalette[n.Int64()]
}

func isValidWSRole(role string) bool {
	switch role {
	case auth.RoleOwner, auth.RoleAdmin, auth.RoleMember, auth.RoleGuest:
		return true
	default:
		return false
	}
}

// ListUsers returns paginated instance users for system administrators.
func (h *Handler) ListUsers(w http.ResponseWriter, r *http.Request) {
	limit, offset := httpx.ParsePagination(r, 50, 200)
	search := escapeILIKEAdmin(strings.TrimSpace(r.URL.Query().Get("q")))
	statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	roleFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("role")))

	var activeFilter *bool
	switch statusFilter {
	case "":
	case "active":
		v := true
		activeFilter = &v
	case "disabled":
		v := false
		activeFilter = &v
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "status must be 'active' or 'disabled'"))
		return
	}

	var adminFilter *bool
	switch roleFilter {
	case "":
	case "admin":
		v := true
		adminFilter = &v
	case "user":
		v := false
		adminFilter = &v
	default:
		httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "role must be 'admin' or 'user'"))
		return
	}

	ctx := r.Context()
	var total int64
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM users u
		WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%' ESCAPE '\' OR u.name ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2::boolean IS NULL OR u.is_active = $2)
		  AND ($3::boolean IS NULL OR u.is_system_admin = $3)
	`, search, activeFilter, adminFilter).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT u.id, u.email, u.name, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       u.is_active, u.is_system_admin,
		       (SELECT COUNT(*) FROM workspace_members wm WHERE wm.user_id = u.id) AS workspace_count,
		       u.created_at, u.updated_at
		FROM users u
		WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%' ESCAPE '\' OR u.name ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2::boolean IS NULL OR u.is_active = $2)
		  AND ($3::boolean IS NULL OR u.is_system_admin = $3)
		ORDER BY u.is_system_admin DESC, u.is_active DESC, u.created_at ASC
		LIMIT $4 OFFSET $5
	`, search, activeFilter, adminFilter, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]AdminUserDTO, 0)
	for rows.Next() {
		var u AdminUserDTO
		var avBackend, avBucket, avKey, avCT string
		if scanErr := rows.Scan(
			&u.ID, &u.Email, &u.Name, &u.AvatarColor,
			&avBackend, &avBucket, &avKey, &avCT,
			&u.IsActive, &u.IsSystemAdmin, &u.WorkspaceCount,
			&u.CreatedAt, &u.UpdatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		u.AvatarURL = storage.ResolveAvatarURL(ctx, h.storage, h.signingSecret, u.ID, avBackend, avBucket, avKey, avCT)
		items = append(items, u)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

type createAdminUserRequest struct {
	Email         string     `json:"email"`
	Name          string     `json:"name"`
	Password      string     `json:"password"`
	IsSystemAdmin bool       `json:"is_system_admin"`
	WorkspaceID   *uuid.UUID `json:"workspace_id,omitempty"`
	WorkspaceRole string     `json:"workspace_role,omitempty"`
}

// CreateUser provisions a new user account (and optional workspace membership).
// Protected by RequireSystemOwner + RequireSessionOnly.
func (h *Handler) CreateUser(w http.ResponseWriter, r *http.Request) {
	actor, err := requireAdminSession(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createAdminUserRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	email, err := normalizeAdminEmail(req.Email)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	name, err := normalizeAdminName(req.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := ValidateStrongPassword(req.Password); err != nil {
		httpx.WriteError(w, err)
		return
	}

	wsRole := strings.ToLower(strings.TrimSpace(req.WorkspaceRole))
	if req.WorkspaceID != nil {
		if wsRole == "" {
			wsRole = auth.RoleMember
		}
		if !isValidWSRole(wsRole) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ROLE", "workspace_role must be one of owner, admin, member, guest"))
			return
		}
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var u AdminUserDTO
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, email, name, password_hash, avatar_color, is_active, is_system_admin)
		VALUES ($1, $2, $3, $4, $5, TRUE, $6)
		RETURNING id, email, name, avatar_color, is_active, is_system_admin, created_at, updated_at
	`, id.New(), email, name, passwordHash, randomAdminAvatarColor(), req.IsSystemAdmin).Scan(
		&u.ID, &u.Email, &u.Name, &u.AvatarColor, &u.IsActive, &u.IsSystemAdmin, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			httpx.WriteError(w, httpx.Conflict("EMAIL_TAKEN", "an account with this email already exists"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.WorkspaceID != nil {
		var wsExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)`, *req.WorkspaceID).Scan(&wsExists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !wsExists {
			httpx.WriteError(w, httpx.NotFound("workspace not found"))
			return
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_members (workspace_id, user_id, role)
			VALUES ($1, $2, $3)
		`, *req.WorkspaceID, u.ID, wsRole); err != nil {
			httpx.WriteError(w, err)
			return
		}
		u.WorkspaceCount = 1
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	slog.Info("admin created user",
		"action", "admin.user.create",
		"actor_user_id", actor.UserID.String(),
		"target_user_id", u.ID.String(),
		"target_email", u.Email,
		"is_system_admin", u.IsSystemAdmin,
		"source_ip", httpx.ClientIP(r),
	)
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "admin.user.create",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "admin created user",
		ActorUserID: &actor.UserID,
		ActorEmail:  actor.Email,
		ActorName:   actor.Name,
		TargetType:  "user",
		TargetID:    u.ID.String(),
		TargetLabel: u.Email,
		Details: map[string]any{
			"is_system_admin": u.IsSystemAdmin,
			"workspace_count": u.WorkspaceCount,
		},
	})
	httpx.WriteJSON(w, http.StatusCreated, u)
}

type updateAdminUserRequest struct {
	Name          *string `json:"name"`
	IsActive      *bool   `json:"is_active"`
	IsSystemAdmin *bool   `json:"is_system_admin"`
}

// UpdateUser updates a user's display name, active state, or system admin flag.
// Disabling a user immediately revokes all active sessions.
func (h *Handler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	actor, err := requireAdminSession(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateAdminUserRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Name == nil && req.IsActive == nil && req.IsSystemAdmin == nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "at least one field must be provided"))
		return
	}

	var normalizedName *string
	if req.Name != nil {
		n, nErr := normalizeAdminName(*req.Name)
		if nErr != nil {
			httpx.WriteError(w, nErr)
			return
		}
		normalizedName = &n
	}

	if targetID == actor.UserID {
		if req.IsActive != nil && !*req.IsActive {
			httpx.WriteError(w, httpx.Conflict("CANNOT_DISABLE_SELF", "you cannot disable your own account"))
			return
		}
		if req.IsSystemAdmin != nil && !*req.IsSystemAdmin {
			httpx.WriteError(w, httpx.Conflict("CANNOT_DEMOTE_SELF", "you cannot remove your own system admin role"))
			return
		}
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curActive, curAdmin bool
	err = tx.QueryRow(ctx, `
		SELECT is_active, is_system_admin
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, targetID).Scan(&curActive, &curAdmin)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("user not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	nextActive := curActive
	if req.IsActive != nil {
		nextActive = *req.IsActive
	}
	nextAdmin := curAdmin
	if req.IsSystemAdmin != nil {
		nextAdmin = *req.IsSystemAdmin
	}

	if curActive && curAdmin && (!nextActive || !nextAdmin) {
		var otherActiveAdmins int64
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM (
				SELECT id FROM users
				WHERE is_system_admin = TRUE AND is_active = TRUE AND id <> $1
				FOR UPDATE
			) AS locked
		`, targetID).Scan(&otherActiveAdmins); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if otherActiveAdmins == 0 {
			httpx.WriteError(w, httpx.Conflict("LAST_SYSTEM_ADMIN", "cannot disable or demote the last active system admin"))
			return
		}
	}

	var u AdminUserDTO
	var avBackend, avBucket, avKey, avCT string
	err = tx.QueryRow(ctx, `
		UPDATE users
		SET name = COALESCE($2, name),
		    is_active = $3,
		    is_system_admin = $4,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, email, name, avatar_color,
		          avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type,
		          is_active, is_system_admin,
		          (SELECT COUNT(*) FROM workspace_members wm WHERE wm.user_id = users.id) AS workspace_count,
		          created_at, updated_at
	`, targetID, normalizedName, nextActive, nextAdmin).Scan(
		&u.ID, &u.Email, &u.Name, &u.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&u.IsActive, &u.IsSystemAdmin, &u.WorkspaceCount,
		&u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if !nextActive {
		if _, err := tx.Exec(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, targetID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	sessionsRevoked := false
	if !nextActive {
		// Sessions are already deleted inside the DB tx; also bump the recovery epoch
		// so cached Redis entries are invalidated even when RevokeAll sees 0 DB rows.
		if h.sessions != nil {
			if revErr := h.sessions.RevokeAll(ctx, targetID); revErr != nil {
				slog.Warn("failed to revoke sessions after disabling user", "target_user_id", targetID.String(), "err", revErr)
			} else {
				sessionsRevoked = true
			}
		}
		if h.redis != nil {
			h.redis.BumpRecoveryEpoch()
		}
	}

	u.AvatarURL = storage.ResolveAvatarURL(ctx, h.storage, h.signingSecret, u.ID, avBackend, avBucket, avKey, avCT)
	slog.Info("admin updated user",
		"action", "admin.user.update",
		"actor_user_id", actor.UserID.String(),
		"target_user_id", u.ID.String(),
		"target_email", u.Email,
		"is_active", u.IsActive,
		"is_system_admin", u.IsSystemAdmin,
		"sessions_revoked", sessionsRevoked,
		"source_ip", httpx.ClientIP(r),
	)
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "admin.user.update",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "admin updated user",
		ActorUserID: &actor.UserID,
		ActorEmail:  actor.Email,
		ActorName:   actor.Name,
		TargetType:  "user",
		TargetID:    u.ID.String(),
		TargetLabel: u.Email,
		Details: map[string]any{
			"is_active":        u.IsActive,
			"is_system_admin":  u.IsSystemAdmin,
			"sessions_revoked": sessionsRevoked,
		},
	})
	httpx.WriteJSON(w, http.StatusOK, u)
}

type resetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// ResetUserPassword allows a system administrator to assist another user by setting a new
// strong password and immediately revoking all of that user's active sessions.
// Protected by RequireSystemOwner + RequireSessionOnly. Never logs or returns passwords/hashes.
func (h *Handler) ResetUserPassword(w http.ResponseWriter, r *http.Request) {
	actor, err := requireAdminSession(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if targetID == actor.UserID {
		httpx.WriteError(w, httpx.BadRequest("USE_PROFILE_PASSWORD_CHANGE", "use your profile security settings to change your own password"))
		return
	}

	var req resetPasswordRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := ValidateStrongPassword(req.NewPassword); err != nil {
		httpx.WriteError(w, err)
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	ctx := r.Context()
	var targetEmail string
	err = h.db.QueryRow(ctx, `
		UPDATE users
		SET password_hash = $2, updated_at = NOW()
		WHERE id = $1
		RETURNING email
	`, targetID, newHash).Scan(&targetEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("user not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	sessionsRevoked := false
	if h.sessions != nil {
		if revErr := h.sessions.RevokeAll(ctx, targetID); revErr != nil {
			httpx.WriteError(w, revErr)
			return
		}
		sessionsRevoked = true
	}

	slog.Info("admin reset user password",
		"action", "admin.user.password_reset",
		"actor_user_id", actor.UserID.String(),
		"target_user_id", targetID.String(),
		"target_email", targetEmail,
		"sessions_revoked", sessionsRevoked,
		"source_ip", httpx.ClientIP(r),
	)
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelSecurity,
		Category:    sysaudit.CategoryUser,
		Action:      "admin.user.password_reset",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "admin reset user password",
		ActorUserID: &actor.UserID,
		ActorEmail:  actor.Email,
		ActorName:   actor.Name,
		TargetType:  "user",
		TargetID:    targetID.String(),
		TargetLabel: targetEmail,
		Details: map[string]any{
			"sessions_revoked": sessionsRevoked,
		},
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"message":          "password updated",
		"sessions_revoked": sessionsRevoked,
	})
}
