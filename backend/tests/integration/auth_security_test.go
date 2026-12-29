//go:build integration

package integration_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestAuthSetupLoginLogoutAndSessionRevocation(t *testing.T) {
	env := newTestEnv(t)

	// 1. Setup succeeds once and creates system admin + default workspace.
	owner := env.setupOwner(t, "admin@infoflow.test", "System Admin", "StrongPass!123", "Acme Corp")

	// 2. Setup is strictly single-use.
	anon := env.newClient()
	anon.expectError(t, http.StatusConflict, "ALREADY_INITIALIZED", http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"email":    "second@infoflow.test",
		"name":     "Second",
		"password": "StrongPass!123",
	})

	// 3. Login rejects bad password and nonexistent email.
	anon.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "WrongPassword!999",
	})
	anon.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "nobody@infoflow.test",
		"password": "StrongPass!123",
	})

	// 4. Fresh login sets session cookie; capture raw cookie before logout.
	loginClient := env.newClient()
	var loginRes struct {
		User struct {
			ID    uuid.UUID `json:"id"`
			Email string    `json:"email"`
		} `json:"user"`
	}
	loginClient.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "StrongPass!123",
	}, &loginRes)
	if loginRes.User.ID != owner.UserID {
		t.Fatalf("login user ID = %s, want %s", loginRes.User.ID, owner.UserID)
	}

	rawCookie := loginClient.sessionCookie()
	if rawCookie == nil || rawCookie.Value == "" {
		t.Fatal("expected infoflow_session cookie after login")
	}

	var me struct {
		ID uuid.UUID `json:"id"`
	}
	loginClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, &me)
	if me.ID != owner.UserID {
		t.Fatalf("/auth/me ID = %s, want %s", me.ID, owner.UserID)
	}

	// 5. Logout revokes session in both Postgres and Redis; replaying old cookie must NOT resurrect it.
	loginClient.mustJSON(t, http.StatusNoContent, http.MethodPost, "/api/v1/auth/logout", nil, nil)

	replayClient := env.newClient()
	replayClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Cookie": auth.CookieName + "=" + rawCookie.Value,
	})

	var dbCount int
	if err := env.pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM user_sessions WHERE token_hash = $1", auth.HashToken(rawCookie.Value)).Scan(&dbCount); err != nil {
		t.Fatalf("query user_sessions: %v", err)
	}
	if dbCount != 0 {
		t.Fatalf("expected revoked session deleted from user_sessions, got count=%d", dbCount)
	}

	// 6. Password change revokes all other active sessions for that user.
	otherSession := env.newClient()
	otherSession.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "StrongPass!123",
	}, nil)
	otherSession.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)

	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_CURRENT_PASSWORD", http.MethodPost, "/api/v1/auth/password", map[string]any{
		"current_password": "Incorrect!123",
		"new_password":     "NewStrongPass!456",
	})
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/auth/password", map[string]any{
		"current_password": "StrongPass!123",
		"new_password":     "NewStrongPass!456",
	}, nil)

	// Old sibling session must now be rejected.
	otherSession.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil)
	// Current client received refreshed session cookie and still works.
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)
	// Login with new password succeeds.
	relogin := env.newClient()
	relogin.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "NewStrongPass!456",
	}, nil)
}

func TestDisabledUserRejectionOnActiveSessionAndPAT(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "admin@infoflow.test", "Admin", "StrongPass!123", "Acme")
	memberClient, memberID := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "member@infoflow.test", "Member", "MemberPass!123", auth.RoleMember, nil)

	// Create PAT while member is active.
	var patRes struct {
		Token string `json:"token"`
	}
	memberClient.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name": "member-ci",
	}, &patRes)
	patClient := env.newPATClient(patRes.Token)

	// Both session and PAT work while active.
	memberClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)
	patClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)

	// Disable user in PostgreSQL.
	if _, err := env.pool.Exec(context.Background(), "UPDATE users SET is_active = FALSE WHERE id = $1", memberID); err != nil {
		t.Fatalf("disable user: %v", err)
	}

	// GET/PATCH /auth/me hit PostgreSQL directly and must reject disabled users immediately
	// even while the short-TTL Redis session cache is still warm.
	memberClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil)
	memberClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodPatch, "/api/v1/auth/me", map[string]any{
		"name": "Disabled Rename",
	})

	// PAT hits PostgreSQL directly -> immediately rejected with 401.
	patClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil)

	// New login is immediately rejected.
	env.newClient().expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "member@infoflow.test",
		"password": "MemberPass!123",
	})

	// Once short-TTL Redis session cache expires/invalidates (epoch bump simulates TTL expiry),
	// active session row in user_sessions is rejected via u.is_active = TRUE join.
	env.rdb.BumpRecoveryEpoch()
	memberClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil)
}

func TestPATVsSessionOnlyGuards(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "admin@infoflow.test", "Admin", "StrongPass!123", "Acme")

	var created struct {
		Token string `json:"token"`
		Item  struct {
			ID     uuid.UUID `json:"id"`
			Prefix string    `json:"prefix"`
		} `json:"item"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":            "automation-bot",
		"expires_in_days": 30,
	}, &created)
	if len(created.Token) <= len(auth.PATPrefix) {
		t.Fatalf("unexpected PAT token: %q", created.Token)
	}

	patClient := env.newPATClient(created.Token)

	// PAT works on standard read and issue write routes without CSRF headers.
	patClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)
	patClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/workspaces", nil, nil)
	patClient.mustJSON(t, http.StatusCreated, http.MethodPost,
		"/api/v1/workspaces/"+owner.WorkspaceID.String()+"/projects/"+owner.DefaultProjectID.String()+"/issues",
		map[string]any{"title": "Created via PAT"}, nil)

	// PAT is strictly rejected with 403 SESSION_REQUIRED on all RequireSessionOnly routes.
	sessionOnlyCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/tokens", nil},
		{http.MethodPost, "/api/v1/tokens", map[string]any{"name": "nested"}},
		{http.MethodDelete, "/api/v1/tokens/" + created.Item.ID.String(), nil},
		{http.MethodPatch, "/api/v1/auth/me", map[string]any{"name": "PAT Rename"}},
		{http.MethodPost, "/api/v1/auth/password", map[string]any{"current_password": "a", "new_password": "b"}},
		{http.MethodDelete, "/api/v1/workspaces/" + owner.WorkspaceID.String(), nil},
		{http.MethodPost, "/api/v1/workspaces/" + owner.WorkspaceID.String() + "/invites", map[string]any{"role": "member"}},
		{http.MethodPost, "/api/v1/workspaces/" + owner.WorkspaceID.String() + "/nodes/auth-codes", map[string]any{"label": "bot"}},
		{http.MethodPost, "/api/v1/admin/backups", map[string]any{"note": "from pat"}},
	}
	for _, tc := range sessionOnlyCases {
		patClient.expectError(t, http.StatusForbidden, "SESSION_REQUIRED", tc.method, tc.path, tc.body)
	}

	// Revoking PAT via interactive session invalidates it immediately.
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, "/api/v1/tokens/"+created.Item.ID.String(), nil, nil)
	patClient.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, "/api/v1/auth/me", nil)
}

func TestCSRFProtectionOnMutationsAndOptionalAuthRoutes(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "admin@infoflow.test", "Admin", "StrongPass!123", "Acme")

	// Disable automatic X-Requested-With header to test raw cookie CSRF defense.
	owner.Client.sendCSRF = false

	// 1. Cookie mutation without X-Requested-With or Origin -> 403 CSRF_REJECTED.
	owner.Client.expectError(t, http.StatusForbidden, "CSRF_REJECTED", http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "No CSRF Header",
	})

	// 2. Cookie mutation with spoofed cross-site Origin -> 403 CSRF_REJECTED.
	owner.Client.expectError(t, http.StatusForbidden, "CSRF_REJECTED", http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Evil Origin",
	}, map[string]string{"Origin": "https://evil.attacker.example"})

	// 3. Cookie mutation with allowed CORS origin succeeds.
	status, _ := owner.Client.doJSON(t, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Allowed Origin WS",
	}, nil, map[string]string{"Origin": "http://127.0.0.1:13000"})
	if status != http.StatusCreated {
		t.Fatalf("allowed origin workspace create status = %d, want 201", status)
	}

	// 4. OptionalAuth routes (logout and accept invite) also enforce CSRF when cookie-authenticated.
	owner.Client.expectError(t, http.StatusForbidden, "CSRF_REJECTED", http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"Origin": "https://evil.attacker.example",
	})
	owner.Client.expectError(t, http.StatusForbidden, "CSRF_REJECTED", http.MethodPost, "/api/v1/auth/logout", nil)

	// Create an invite first (re-enabling CSRF header for the creation call).
	owner.Client.sendCSRF = true
	var inv struct {
		Token string `json:"token"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/workspaces/"+owner.WorkspaceID.String()+"/invites", map[string]any{
		"role": "member",
	}, &inv)

	// Cookie-authenticated user hitting OptionalAuth accept invite with spoofed Origin -> 403 CSRF_REJECTED.
	owner.Client.sendCSRF = false
	owner.Client.expectError(t, http.StatusForbidden, "CSRF_REJECTED", http.MethodPost, "/api/v1/invites/"+inv.Token+"/accept", map[string]any{}, map[string]string{
		"Origin": "https://evil.attacker.example",
	})
}

func TestRegistrationToggleAndSystemAdminSeparation(t *testing.T) {
	// Part A: Registration disabled by default.
	envDisabled := newTestEnv(t, withAllowRegistration(false))
	envDisabled.setupOwner(t, "root@infoflow.test", "Root", "StrongPass!123", "RootWS")
	envDisabled.newClient().expectError(t, http.StatusForbidden, "REGISTRATION_DISABLED", http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "new@infoflow.test",
		"name":     "New User",
		"password": "StrongPass!123",
	})

	// Part B: Registration enabled + strict separation between is_system_admin and workspace owner.
	env := newTestEnv(t, withAllowRegistration(true))
	sysAdmin := env.setupOwner(t, "sysadmin@infoflow.test", "SysAdmin", "StrongPass!123", "SysWS")

	regularClient := env.newClient()
	var regRes struct {
		User struct {
			ID            uuid.UUID `json:"id"`
			IsSystemAdmin bool      `json:"is_system_admin"`
		} `json:"user"`
	}
	regularClient.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "tenant-owner@infoflow.test",
		"name":     "Tenant Owner",
		"password": "StrongPass!123",
	}, &regRes)
	if regRes.User.IsSystemAdmin {
		t.Fatal("self-registered user must NOT be is_system_admin")
	}

	// Duplicate registration returns 409 EMAIL_TAKEN.
	env.newClient().expectError(t, http.StatusConflict, "EMAIL_TAKEN", http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "tenant-owner@infoflow.test",
		"name":     "Dup",
		"password": "StrongPass!123",
	})

	// Regular user creates their own workspace where they ARE workspace role = owner.
	var ownWS struct {
		ID   uuid.UUID `json:"id"`
		Role string    `json:"role"`
	}
	regularClient.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Tenant Workspace",
	}, &ownWS)
	if ownWS.Role != auth.RoleOwner {
		t.Fatalf("expected regular user to own their workspace, got role=%q", ownWS.Role)
	}

	// Workspace owner without is_system_admin MUST get 403 ADMIN_REQUIRED on /admin/* and /nodes/releases POST.
	regularClient.expectError(t, http.StatusForbidden, "ADMIN_REQUIRED", http.MethodGet, "/api/v1/admin/overview", nil)
	regularClient.expectError(t, http.StatusForbidden, "ADMIN_REQUIRED", http.MethodGet, "/api/v1/admin/migrations", nil)
	regularClient.expectError(t, http.StatusForbidden, "ADMIN_REQUIRED", http.MethodGet, "/api/v1/admin/backups", nil)

	relStatus, relEnv := regularClient.doMultipart(
		t, http.MethodPost, "/api/v1/workspaces/"+ownWS.ID.String()+"/nodes/releases",
		map[string]string{"version": "1.0.0", "os": "linux", "arch": "amd64"},
		"binary", "infoflow-agent", "application/octet-stream", []byte("fake-elf-binary"),
	)
	if relStatus != http.StatusForbidden || relEnv.Error == nil || relEnv.Error.Code != "ADMIN_REQUIRED" {
		t.Fatalf("non-system-admin release upload = %d (%+v), want 403 ADMIN_REQUIRED", relStatus, relEnv.Error)
	}

	// System admin succeeds on /admin/overview and /nodes/releases POST.
	sysAdmin.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/overview", nil, nil)
	adminRelStatus, adminRelEnv := sysAdmin.Client.doMultipart(
		t, http.MethodPost, "/api/v1/workspaces/"+sysAdmin.WorkspaceID.String()+"/nodes/releases",
		map[string]string{"version": "1.0.0", "os": "linux", "arch": "amd64", "is_latest": "true"},
		"binary", "infoflow-agent", "application/octet-stream", []byte("fake-elf-binary"),
	)
	if adminRelStatus != http.StatusCreated {
		t.Fatalf("system admin release upload = %d (%+v), want 201", adminRelStatus, adminRelEnv.Error)
	}
}

func TestPreInitRegistrationBlockedAndStatusConsistency(t *testing.T) {
	env := newTestEnv(t, withAllowRegistration(true))
	anon := env.newClient()

	// Before setup: /system/status must report initialized=false and registration_open=false.
	var preStatus struct {
		Initialized      bool `json:"initialized"`
		RegistrationOpen bool `json:"registration_open"`
	}
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/system/status", nil, &preStatus)
	if preStatus.Initialized {
		t.Fatal("expected initialized=false before setup")
	}
	if preStatus.RegistrationOpen {
		t.Fatal("expected registration_open=false before setup even when allowRegistration=true")
	}

	// Before setup: /auth/register must fail with 409 NOT_INITIALIZED and leave users empty.
	anon.expectError(t, http.StatusConflict, "NOT_INITIALIZED", http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "early@infoflow.test",
		"name":     "Early Attacker",
		"password": "StrongPass!123",
	})
	var userCount int64
	if err := env.pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if userCount != 0 {
		t.Fatalf("expected 0 users after rejected pre-init register, got %d", userCount)
	}

	// First-run setup still succeeds cleanly.
	env.setupOwner(t, "admin@infoflow.test", "System Admin", "StrongPass!123", "Acme Corp")

	// After setup: /system/status reports initialized=true and registration_open=true, and register succeeds.
	var postStatus struct {
		Initialized      bool `json:"initialized"`
		RegistrationOpen bool `json:"registration_open"`
	}
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/system/status", nil, &postStatus)
	if !postStatus.Initialized || !postStatus.RegistrationOpen {
		t.Fatalf("expected initialized=true and registration_open=true after setup, got %+v", postStatus)
	}

	env.newClient().mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "member@infoflow.test",
		"name":     "Regular Member",
		"password": "StrongPass!123",
	}, nil)
}
