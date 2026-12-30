package compute

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMaskedQueueHidesForeignWorkspaceFields(t *testing.T) {
	viewerWS := uuid.New()
	foreignWS := uuid.New()
	viewerUser := uuid.New()
	foreignUser := uuid.New()
	bundleID := uuid.New()
	started := time.Date(2026, 12, 29, 8, 15, 0, 0, time.UTC)

	cases := []struct {
		name      string
		status    string
		pos       int
		startedAt *time.Time
	}{
		{name: "running_with_started_at", status: "running", pos: 0, startedAt: &started},
		{name: "queued_with_nil_started_at", status: "queued", pos: 2, startedAt: nil},
	}

	wantKeys := []string{"is_external", "queue_position", "started_at", "status"}
	forbiddenKeys := []string{
		"id", "workspace_id", "node_id", "name", "command", "submitted_by",
		"submitter_name", "env_preset", "extra_env", "bundle_id",
		"working_subdir", "output_subdir", "log_tail", "artifacts_summary",
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := QueueJobRow{
				ID:                      uuid.New(),
				WorkspaceID:             foreignWS,
				NodeID:                  uuid.New(),
				SubmittedBy:             &foreignUser,
				SubmitterName:           "Secret Foreign User",
				Source:                  "mcp",
				Name:                    "top-secret-rl-run",
				Command:                 "python train.py --api-key=secret",
				EnvPreset:               "conda:rl-cuda12",
				AutoInstallRequirements: true,
				ExtraEnv:                map[string]string{"WANDB_API_KEY": "secret"},
				BundleID:                &bundleID,
				WorkingSubdir:           "exp1",
				OutputSubdir:            "ckpts",
				Status:                  tc.status,
				Priority:                10,
				TimeoutSec:              3600,
				QueuedAt:                started.Add(-time.Minute),
				StartedAt:               tc.startedAt,
				CreatedAt:               started.Add(-time.Minute),
			}

			// Even a workspace admin MUST NOT see foreign workspace fields.
			entry := BuildQueueEntry(row, viewerWS, viewerUser, true, tc.pos)
			raw, err := json.Marshal(entry)
			if err != nil {
				t.Fatalf("marshal foreign queue entry: %v", err)
			}

			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal foreign queue entry: %v", err)
			}

			gotKeys := make([]string, 0, len(decoded))
			for k := range decoded {
				gotKeys = append(gotKeys, k)
			}
			sort.Strings(gotKeys)

			if !reflect.DeepEqual(gotKeys, wantKeys) {
				t.Fatalf("foreign queue entry keys mismatch: got=%v want=%v raw=%s", gotKeys, wantKeys, string(raw))
			}
			for _, bad := range forbiddenKeys {
				if _, exists := decoded[bad]; exists {
					t.Fatalf("foreign queue entry leaked forbidden field %q: %s", bad, string(raw))
				}
			}
			if decoded["is_external"] != true {
				t.Fatalf("expected is_external=true, got %v", decoded["is_external"])
			}
			if decoded["status"] != tc.status {
				t.Fatalf("expected status=%s, got %v", tc.status, decoded["status"])
			}
			if decoded["queue_position"] != float64(tc.pos) {
				t.Fatalf("expected queue_position=%d, got %v", tc.pos, decoded["queue_position"])
			}
			if tc.startedAt != nil {
				if decoded["started_at"] != tc.startedAt.Format(time.RFC3339) {
					t.Fatalf("expected started_at=%s, got %v", tc.startedAt.Format(time.RFC3339), decoded["started_at"])
				}
			} else if decoded["started_at"] != nil {
				t.Fatalf("expected started_at=null, got %v", decoded["started_at"])
			}
		})
	}
}

func TestSameWorkspaceMemberQueueRedactsCommandAndEnv(t *testing.T) {
	wsID := uuid.New()
	alice := uuid.New()
	bob := uuid.New()
	bundleID := uuid.New()
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)

	row := QueueJobRow{
		ID:                      uuid.New(),
		WorkspaceID:             wsID,
		NodeID:                  uuid.New(),
		SubmittedBy:             &alice,
		SubmitterName:           "Alice",
		Source:                  "web",
		Name:                    "matlab-sim-v2",
		Command:                 "run('secret_model.m')",
		EnvPreset:               "matlab:R2024b",
		AutoInstallRequirements: true,
		ExtraEnv:                map[string]string{"TOKEN": "super-secret"},
		BundleID:                &bundleID,
		WorkingSubdir:           "sim",
		OutputSubdir:            "results",
		Status:                  "queued",
		Priority:                0,
		TimeoutSec:              7200,
		QueuedAt:                now,
		StartedAt:               nil,
		CreatedAt:               now,
	}

	// Bob (ordinary member) viewing Alice's job.
	bobEntry := BuildQueueEntry(row, wsID, bob, false, 1)
	raw, err := json.Marshal(bobEntry)
	if err != nil {
		t.Fatalf("marshal bob entry: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal bob entry: %v", err)
	}
	if got["is_external"] != false {
		t.Fatalf("expected is_external=false, got %v", got["is_external"])
	}
	if got["name"] != "matlab-sim-v2" || got["status"] != "queued" || got["submitter_name"] != "Alice" || got["queue_position"] != float64(1) {
		t.Fatalf("expected collaborative metadata preserved, got %s", string(raw))
	}
	if got["command"] != "" {
		t.Fatalf("expected command redacted to empty string for other member, got %q", got["command"])
	}
	envMap, ok := got["extra_env"].(map[string]any)
	if !ok || len(envMap) != 0 {
		t.Fatalf("expected extra_env redacted to empty object for other member, got %v", got["extra_env"])
	}
	if got["is_mine"] != false {
		t.Fatalf("expected is_mine=false, got %v", got["is_mine"])
	}
	if got["working_subdir"] != "" || got["output_subdir"] != "" || got["bundle_id"] != nil {
		t.Fatalf("expected internal paths/bundle redacted for other member, got %s", string(raw))
	}
	if got["auto_install_requirements"] != false {
		t.Fatalf("expected auto_install_requirements redacted to false for other member, got %v", got["auto_install_requirements"])
	}

	// Alice (owner of the job) sees full command and extra_env.
	aliceEntry := BuildQueueEntry(row, wsID, alice, false, 1).(LocalQueueEntry)
	if aliceEntry.Command != row.Command || aliceEntry.ExtraEnv["TOKEN"] != "super-secret" || !aliceEntry.IsMine {
		t.Fatalf("expected submitter to see own command and extra_env, got %+v", aliceEntry)
	}

	// Workspace admin sees full command and extra_env for Alice's job.
	adminEntry := BuildQueueEntry(row, wsID, bob, true, 1).(LocalQueueEntry)
	if adminEntry.Command != row.Command || adminEntry.ExtraEnv["TOKEN"] != "super-secret" || adminEntry.IsMine {
		t.Fatalf("expected workspace admin to see full command and extra_env, got %+v", adminEntry)
	}
}

func TestUpdateWorkspaceBindingRejectsSharedDataDirs(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
	})

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleAdmin, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{})
	wsID := uuid.New()
	nodeID := uuid.New()
	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}

	r := chi.NewRouter()
	r.Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/binding", h.UpdateWorkspaceBinding)
	r.Put("/nodes/{nodeId}/bindings", h.UpsertNodeBinding)

	cases := []struct {
		name     string
		method   string
		path     string
		body     string
		wantCode string
	}{
		{
			name:     "workspace_binding_shared_data_dirs_array",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"max_concurrency":2,"shared_data_dirs":[{"alias":"etc","path":"/etc"}]}`,
			wantCode: "SHARED_DATA_DIRS_READONLY",
		},
		{
			name:     "workspace_binding_shared_data_dirs_null",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"shared_data_dirs":null}`,
			wantCode: "SHARED_DATA_DIRS_READONLY",
		},
		{
			name:     "workspace_binding_shared_data_dirs_case_insensitive",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"Shared_Data_Dirs":[]}`,
			wantCode: "SHARED_DATA_DIRS_READONLY",
		},
		{
			name:     "upsert_node_binding_shared_data_dirs",
			method:   http.MethodPut,
			path:     "/nodes/" + nodeID.String() + "/bindings",
			body:     `{"workspace_id":"` + wsID.String() + `","shared_data_dirs":[{"alias":"rl","path":"/data"}]}`,
			wantCode: "SHARED_DATA_DIRS_READONLY",
		},
		{
			name:     "workspace_binding_unknown_field_rejected",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"unexpected_field":true}`,
			wantCode: "INVALID_JSON",
		},
		{
			name:     "workspace_binding_max_concurrency_too_low",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"max_concurrency":0}`,
			wantCode: "INVALID_MAX_CONCURRENCY",
		},
		{
			name:     "workspace_binding_max_concurrency_too_high",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"max_concurrency":65}`,
			wantCode: "INVALID_MAX_CONCURRENCY",
		},
		{
			name:     "workspace_binding_storage_quota_too_low",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"storage_quota_gb":0}`,
			wantCode: "INVALID_STORAGE_QUOTA",
		},
		{
			name:     "workspace_binding_storage_quota_too_high",
			method:   http.MethodPatch,
			path:     "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding",
			body:     `{"storage_quota_gb":102401}`,
			wantCode: "INVALID_STORAGE_QUOTA",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 Bad Request, got %d: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error JSON: %v", err)
			}
			if body.Error.Code != tc.wantCode {
				t.Fatalf("expected error code %q, got %q (%s)", tc.wantCode, body.Error.Code, rec.Body.String())
			}
		})
	}
}

func TestAuthorizeComputeAccessMatrix(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	h := NewHandler(nil, node.NewHub(), nil, Options{})

	enabledBinding := WorkspaceBindingDTO{
		ID:             uuid.New(),
		NodeID:         nodeID,
		WorkspaceID:    wsID,
		Enabled:        true,
		AllowMCP:       true,
		AllowMCPSubmit: false,
		MaxConcurrency: 2,
		StorageQuotaGB: 200,
	}
	disabledBinding := enabledBinding
	disabledBinding.Enabled = false

	cases := []struct {
		name           string
		wsRole         string
		wsRoleErr      error
		isSysAdmin     bool
		binding        WorkspaceBindingDTO
		bindingErr     error
		memberOK       bool
		requireAdmin   bool
		wantStatus     int
		wantCode       string
		wantIsAdmin    bool
		wantCanSubmit  bool
		wantAllowMCP   bool
		wantAllowSub   bool
		wantIsSysAdmin bool
	}{
		{
			name:       "guest_forbidden",
			wsRole:     auth.RoleGuest,
			binding:    enabledBinding,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "non_workspace_member_not_found",
			wsRoleErr:  httpx.NotFound("workspace not found"),
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "unbound_workspace_not_found",
			wsRole:     auth.RoleAdmin,
			bindingErr: httpx.NotFound("compute node not found"),
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "unauthorized_member_forbidden",
			wsRole:     auth.RoleMember,
			binding:    enabledBinding,
			memberOK:   false,
			wantStatus: http.StatusForbidden,
		},
		{
			name:          "authorized_member_can_submit_not_admin",
			wsRole:        auth.RoleMember,
			binding:       enabledBinding,
			memberOK:      true,
			requireAdmin:  false,
			wantIsAdmin:   false,
			wantCanSubmit: true,
			wantAllowMCP:  true,
			wantAllowSub:  false,
		},
		{
			name:         "authorized_member_require_admin_forbidden",
			wsRole:       auth.RoleMember,
			binding:      enabledBinding,
			memberOK:     true,
			requireAdmin: true,
			wantStatus:   http.StatusForbidden,
		},
		{
			name:          "workspace_admin_is_admin",
			wsRole:        auth.RoleAdmin,
			binding:       enabledBinding,
			requireAdmin:  true,
			wantIsAdmin:   true,
			wantCanSubmit: true,
			wantAllowMCP:  true,
			wantAllowSub:  false,
		},
		{
			name:          "workspace_owner_is_admin",
			wsRole:        auth.RoleOwner,
			binding:       enabledBinding,
			requireAdmin:  false,
			wantIsAdmin:   true,
			wantCanSubmit: true,
			wantAllowMCP:  true,
			wantAllowSub:  false,
		},
		{
			name:           "sysadmin_member_not_ws_admin",
			wsRole:         auth.RoleMember,
			isSysAdmin:     true,
			binding:        enabledBinding,
			memberOK:       true,
			requireAdmin:   false,
			wantIsAdmin:    false,
			wantCanSubmit:  true,
			wantAllowMCP:   true,
			wantAllowSub:   false,
			wantIsSysAdmin: true,
		},
		{
			name:         "disabled_binding_rejects_member",
			wsRole:       auth.RoleMember,
			binding:      disabledBinding,
			memberOK:     true,
			requireAdmin: false,
			wantStatus:   http.StatusForbidden,
			wantCode:     "NODE_DISABLED",
		},
		{
			name:         "disabled_binding_rejects_admin_non_admin_op",
			wsRole:       auth.RoleAdmin,
			binding:      disabledBinding,
			requireAdmin: false,
			wantStatus:   http.StatusForbidden,
			wantCode:     "NODE_DISABLED",
		},
		{
			name:          "disabled_binding_allows_admin_config_op",
			wsRole:        auth.RoleAdmin,
			binding:       disabledBinding,
			requireAdmin:  true,
			wantIsAdmin:   true,
			wantCanSubmit: false,
			wantAllowMCP:  false,
			wantAllowSub:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
				return tc.wsRole, tc.wsRoleErr
			}
			isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
				return tc.isSysAdmin, nil
			}
			loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
				return tc.binding, tc.bindingErr
			}
			isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
				return tc.memberOK, nil
			}

			access, err := h.AuthorizeComputeAccess(context.Background(), wsID, nodeID, userID, tc.requireAdmin)
			if tc.wantStatus != 0 {
				if err == nil {
					t.Fatalf("expected error status %d, got nil (access=%+v)", tc.wantStatus, access)
				}
				apiErr, ok := err.(*httpx.APIError)
				if !ok {
					t.Fatalf("expected *httpx.APIError, got %T: %v", err, err)
				}
				if apiErr.Status != tc.wantStatus {
					t.Fatalf("expected status %d, got %d (%s)", tc.wantStatus, apiErr.Status, apiErr.Code)
				}
				if tc.wantCode != "" && apiErr.Code != tc.wantCode {
					t.Fatalf("expected code %q, got %q", tc.wantCode, apiErr.Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if access.IsAdmin != tc.wantIsAdmin || access.CanSubmit != tc.wantCanSubmit ||
				access.AllowMCP != tc.wantAllowMCP || access.AllowMCPSubmit != tc.wantAllowSub ||
				access.IsSystemAdmin != tc.wantIsSysAdmin || access.WorkspaceRole != tc.wsRole {
				t.Fatalf("unexpected access: %+v", access)
			}
		})
	}
}

func TestSessionOnlyAndSystemAdminGuards(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	targetWsID := uuid.New()
	userID := uuid.New()
	h := NewHandler(nil, node.NewHub(), nil, Options{})

	r := chi.NewRouter()
	r.Get("/nodes/{nodeId}/bindings", h.ListNodeBindings)
	r.Put("/nodes/{nodeId}/bindings", h.UpsertNodeBinding)
	r.Delete("/nodes/{nodeId}/bindings/{targetWsId}", h.DeleteNodeBinding)
	r.Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/binding", h.UpdateWorkspaceBinding)
	r.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/members", h.ListNodeMembers)
	r.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/members", h.GrantNodeMember)
	r.Delete("/workspaces/{wsId}/compute/nodes/{nodeId}/members/{userId}", h.RevokeNodeMember)

	sysadminRoutes := []struct {
		name, method, path, body string
	}{
		{"ListNodeBindings", http.MethodGet, "/nodes/" + nodeID.String() + "/bindings", ""},
		{"UpsertNodeBinding", http.MethodPut, "/nodes/" + nodeID.String() + "/bindings", `{"workspace_id":"` + targetWsID.String() + `"}`},
		{"DeleteNodeBinding", http.MethodDelete, "/nodes/" + nodeID.String() + "/bindings/" + targetWsID.String(), ""},
	}
	for _, tc := range sysadminRoutes {
		t.Run(tc.name+"_rejects_non_sysadmin", func(t *testing.T) {
			isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ADMIN_REQUIRED") {
				t.Fatalf("expected 403 ADMIN_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
			}
		})
		t.Run(tc.name+"_rejects_pat", func(t *testing.T) {
			isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return true, nil }
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
				t.Fatalf("expected 403 SESSION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	wsAdminRoutes := []struct {
		name, method, path, body string
	}{
		{"UpdateWorkspaceBinding", http.MethodPatch, "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/binding", `{}`},
		{"ListNodeMembers", http.MethodGet, "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/members", ""},
		{"GrantNodeMember", http.MethodPost, "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/members", `{"user_id":"` + userID.String() + `"}`},
		{"RevokeNodeMember", http.MethodDelete, "/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/members/" + userID.String(), ""},
	}
	for _, tc := range wsAdminRoutes {
		t.Run(tc.name+"_rejects_member", func(t *testing.T) {
			getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleMember, nil }
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for member, got %d: %s", rec.Code, rec.Body.String())
			}
		})
		t.Run(tc.name+"_rejects_pat", func(t *testing.T) {
			getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleAdmin, nil }
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
				t.Fatalf("expected 403 SESSION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSharedDataDirsRedactionAndDisplayNameFallback(t *testing.T) {
	binding := WorkspaceBindingDTO{
		DisplayName: "",
		SharedDataDirs: []SharedDataDirDTO{
			{Alias: "rl_datasets", Path: "D:/datasets/rl"},
		},
	}

	if got := effectiveDisplayName("gpu-01", binding.DisplayName); got != "gpu-01" {
		t.Fatalf("expected fallback display name gpu-01, got %q", got)
	}
	if got := effectiveDisplayName("gpu-01", "RL Lab"); got != "RL Lab" {
		t.Fatalf("expected custom display name RL Lab, got %q", got)
	}

	memberBinding := redactBindingForViewer(binding, false)
	if len(memberBinding.SharedDataDirs) != 1 || memberBinding.SharedDataDirs[0].Alias != "rl_datasets" || memberBinding.SharedDataDirs[0].Path != "" {
		t.Fatalf("expected host path stripped for non-admin member, got %+v", memberBinding.SharedDataDirs)
	}

	adminBinding := redactBindingForViewer(binding, true)
	if adminBinding.SharedDataDirs[0].Path != "D:/datasets/rl" {
		t.Fatalf("expected host path preserved for admin, got %+v", adminBinding.SharedDataDirs)
	}
}

func TestGetComputeNodeDisabledBindingVisibility(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origNode := loadComputeNodeFn
	origMember := isMemberAuthorizedFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadComputeNodeFn = origNode
		isMemberAuthorizedFn = origMember
	})
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	h := NewHandler(nil, node.NewHub(), nil, Options{})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/compute/nodes/{nodeId}", h.GetComputeNode)

	loadComputeNodeFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (ComputeNodeDTO, error) {
		return ComputeNodeDTO{
			ID:          nodeID,
			WorkspaceID: wsID,
			Name:        "gpu-01",
			DisplayName: "gpu-01",
			NodeKind:    node.NodeKindCompute,
			Binding: WorkspaceBindingDTO{
				NodeID:      nodeID,
				WorkspaceID: wsID,
				Enabled:     false,
				SharedDataDirs: []SharedDataDirDTO{
					{Alias: "rl_data", Path: "D:/data/rl"},
				},
			},
		}, nil
	}

	// Authorized member cannot see disabled binding (hidden as 404).
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleMember, nil }
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }
	reqMem := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String(), nil)
	reqMem = reqMem.WithContext(auth.ContextWithPrincipal(reqMem.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
	recMem := httptest.NewRecorder()
	r.ServeHTTP(recMem, reqMem)
	if recMem.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for member on disabled binding, got %d: %s", recMem.Code, recMem.Body.String())
	}

	// Unauthorized member always gets 403 (no enabled/disabled state oracle).
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return false, nil }
	reqUnauth := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String(), nil)
	reqUnauth = reqUnauth.WithContext(auth.ContextWithPrincipal(reqUnauth.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
	recUnauth := httptest.NewRecorder()
	r.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized member on disabled binding, got %d: %s", recUnauth.Code, recUnauth.Body.String())
	}

	// Workspace admin sees disabled binding clearly marked enabled=false and can_submit=false.
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleAdmin, nil }
	reqAdmin := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String(), nil)
	reqAdmin = reqAdmin.WithContext(auth.ContextWithPrincipal(reqAdmin.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	recAdmin := httptest.NewRecorder()
	r.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin on disabled binding, got %d: %s", recAdmin.Code, recAdmin.Body.String())
	}
	var resp struct {
		Data ComputeNodeDTO `json:"data"`
	}
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode admin response: %v", err)
	}
	if resp.Data.Binding.Enabled || resp.Data.CanSubmit || !resp.Data.IsAdmin {
		t.Fatalf("unexpected admin disabled node DTO: %+v", resp.Data)
	}
	if len(resp.Data.Binding.SharedDataDirs) != 1 || resp.Data.Binding.SharedDataDirs[0].Path != "D:/data/rl" {
		t.Fatalf("expected admin to retain shared_data_dirs path, got %+v", resp.Data.Binding.SharedDataDirs)
	}
}

func TestComputeNodeDTOUpdateEnrichment(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origNode := loadComputeNodeFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadComputeNodeFn = origNode
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	hub := node.NewHub()
	now := time.Now().UTC().Truncate(time.Second)
	hub.SetUpdateStatus(nodeID, node.NodeUpdateStatus{
		TargetVersion: "0.4.0",
		Stage:         "downloading",
		Message:       "50%",
		UpdatedAt:     now,
	})

	var resolvedArgs [3]string
	h := NewHandler(nil, hub, nil, Options{}).WithReleaseVersionResolver(func(_ context.Context, agentKind, osName, arch string) string {
		resolvedArgs = [3]string{agentKind, osName, arch}
		return "0.4.0"
	})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/compute/nodes/{nodeId}", h.GetComputeNode)

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleAdmin, nil }
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return true, nil }
	loadComputeNodeFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (ComputeNodeDTO, error) {
		var stCopy *node.NodeUpdateStatus
		if st, ok := hub.GetUpdateStatus(nodeID); ok {
			cp := st
			stCopy = &cp
		}
		return ComputeNodeDTO{
			ID:           nodeID,
			WorkspaceID:  wsID,
			Name:         "win-gpu-01",
			DisplayName:  "win-gpu-01",
			NodeKind:     node.NodeKindCompute,
			Status:       node.StatusOnline,
			Platform:     "windows",
			OSName:       "Windows 11 Pro",
			Arch:         "x86_64",
			AgentVersion: "0.3.0",
			AutoUpdate:   true,
			UpdateStatus: stCopy,
			Binding: WorkspaceBindingDTO{
				NodeID:      nodeID,
				WorkspaceID: wsID,
				Enabled:     true,
			},
		}, nil
	}

	req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String(), nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if resolvedArgs != [3]string{node.NodeKindCompute, "windows", "amd64"} {
		t.Fatalf("unexpected resolver args: %+v", resolvedArgs)
	}
	var resp struct {
		Data ComputeNodeDTO `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Data.AutoUpdate || !resp.Data.IsSystemAdmin || resp.Data.AvailableVersion != "0.4.0" {
		t.Fatalf("unexpected update enrichment: %+v", resp.Data)
	}
	if resp.Data.UpdateStatus == nil || resp.Data.UpdateStatus.Stage != "downloading" || resp.Data.UpdateStatus.TargetVersion != "0.4.0" {
		t.Fatalf("unexpected update_status: %+v", resp.Data.UpdateStatus)
	}

	// Revoked nodes and up-to-date nodes must not advertise available_version.
	revoked := ComputeNodeDTO{
		Status:       node.StatusRevoked,
		Platform:     "linux",
		Arch:         "aarch64",
		AgentVersion: "0.1.0",
	}
	h.enrichComputeNodeUpdateInfo(context.Background(), &revoked)
	if revoked.AvailableVersion != "" {
		t.Fatalf("expected empty available_version for revoked node, got %q", revoked.AvailableVersion)
	}

	upToDate := ComputeNodeDTO{
		Status:       node.StatusOnline,
		Platform:     "linux",
		Arch:         "aarch64",
		AgentVersion: "0.4.0",
	}
	h.enrichComputeNodeUpdateInfo(context.Background(), &upToDate)
	if resolvedArgs != [3]string{node.NodeKindCompute, "linux", "arm64"} {
		t.Fatalf("unexpected linux arm64 resolver args: %+v", resolvedArgs)
	}
	if upToDate.AvailableVersion != "" {
		t.Fatalf("expected empty available_version for up-to-date node, got %q", upToDate.AvailableVersion)
	}
}

func TestGetNodeQueueHandlerMaskingAndPositions(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	origQueue := listQueueRowsFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
		listQueueRowsFn = origQueue
	})

	wsID := uuid.New()
	otherWS := uuid.New()
	nodeID := uuid.New()
	alice := uuid.New()
	bob := uuid.New()
	started := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleMember, nil }
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	listQueueRowsFn = func(_ *Handler, _ context.Context, _ uuid.UUID) ([]QueueJobRow, error) {
		return []QueueJobRow{
			{ID: uuid.New(), WorkspaceID: otherWS, NodeID: nodeID, Name: "foreign-secret", Command: "rm -rf /", Status: "running", StartedAt: &started},
			{ID: uuid.New(), WorkspaceID: wsID, NodeID: nodeID, SubmittedBy: &alice, SubmitterName: "Alice", Name: "alice-job", Command: "python secret.py", ExtraEnv: map[string]string{"KEY": "val"}, Status: "queued"},
			{ID: uuid.New(), WorkspaceID: wsID, NodeID: nodeID, SubmittedBy: &bob, SubmitterName: "Bob", Name: "bob-job", Command: "python own.py", ExtraEnv: map[string]string{"OWN": "1"}, Status: "queued"},
		}, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/queue", h.GetNodeQueue)

	// Member Bob sees masked foreign job at pos 0, redacted Alice job at pos 1, full own job at pos 2.
	req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/queue", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: bob, AuthKind: auth.AuthPAT}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for member queue view, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode queue response: %v", err)
	}
	if len(resp.Data) != 3 {
		t.Fatalf("expected 3 queue items, got %d", len(resp.Data))
	}
	// Item 0: foreign workspace masked to exact 4 keys.
	if len(resp.Data[0]) != 4 || resp.Data[0]["is_external"] != true || resp.Data[0]["queue_position"] != float64(0) {
		t.Fatalf("foreign queue item leaked or wrong position: %+v", resp.Data[0])
	}
	// Item 1: Alice's job redacted for Bob.
	if resp.Data[1]["name"] != "alice-job" || resp.Data[1]["command"] != "" || resp.Data[1]["queue_position"] != float64(1) {
		t.Fatalf("expected Alice job redacted at pos 1, got %+v", resp.Data[1])
	}
	// Item 2: Bob's own job unredacted at pos 2.
	if resp.Data[2]["name"] != "bob-job" || resp.Data[2]["command"] != "python own.py" || resp.Data[2]["queue_position"] != float64(2) {
		t.Fatalf("expected Bob own job visible at pos 2, got %+v", resp.Data[2])
	}

	// Disabled binding blocks member (403 NODE_DISABLED) but still lets workspace admin inspect draining queue.
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{NodeID: nodeID, WorkspaceID: wsID, Enabled: false}, nil
	}
	reqMemDis := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/queue", nil)
	reqMemDis = reqMemDis.WithContext(auth.ContextWithPrincipal(reqMemDis.Context(), auth.Principal{UserID: bob, AuthKind: auth.AuthCookie}))
	recMemDis := httptest.NewRecorder()
	r.ServeHTTP(recMemDis, reqMemDis)
	if recMemDis.Code != http.StatusForbidden || !strings.Contains(recMemDis.Body.String(), "NODE_DISABLED") {
		t.Fatalf("expected 403 NODE_DISABLED for member on disabled binding queue, got %d: %s", recMemDis.Code, recMemDis.Body.String())
	}

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleAdmin, nil }
	reqAdmDis := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/queue", nil)
	reqAdmDis = reqAdmDis.WithContext(auth.ContextWithPrincipal(reqAdmDis.Context(), auth.Principal{UserID: bob, AuthKind: auth.AuthCookie}))
	recAdmDis := httptest.NewRecorder()
	r.ServeHTTP(recAdmDis, reqAdmDis)
	if recAdmDis.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin inspecting disabled binding queue, got %d: %s", recAdmDis.Code, recAdmDis.Body.String())
	}
}

type stubRow struct {
	scanFn func(dest ...any) error
}

func (r stubRow) Scan(dest ...any) error {
	return r.scanFn(dest...)
}

type stubTxQuerier struct {
	execCalls     []string
	queryRowCalls []string
	rowsAffected  int64
	memberDTO     ComputeNodeMemberDTO
	avatarBackend string
	avatarBucket  string
	avatarKey     string
	avatarCT      string
}

func (s *stubTxQuerier) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	s.execCalls = append(s.execCalls, sql)
	return pgconn.NewCommandTag("INSERT 0 " + string(rune('0'+s.rowsAffected))), nil
}

func (s *stubTxQuerier) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	s.queryRowCalls = append(s.queryRowCalls, sql)
	m := s.memberDTO
	return stubRow{scanFn: func(dest ...any) error {
		*(dest[0].(*uuid.UUID)) = m.ID
		*(dest[1].(*uuid.UUID)) = m.WorkspaceID
		*(dest[2].(*uuid.UUID)) = m.NodeID
		*(dest[3].(*uuid.UUID)) = m.UserID
		*(dest[4].(*string)) = m.UserName
		*(dest[5].(*string)) = m.UserEmail
		*(dest[6].(*string)) = m.AvatarColor
		*(dest[7].(*string)) = s.avatarBackend
		*(dest[8].(*string)) = s.avatarBucket
		*(dest[9].(*string)) = s.avatarKey
		*(dest[10].(*string)) = s.avatarCT
		*(dest[11].(**uuid.UUID)) = m.GrantedBy
		*(dest[12].(*time.Time)) = m.CreatedAt
		return nil
	}}
}

func TestWriteReadbackSQLRoutesToWritePool(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"upsertNodeBindingSQL", upsertNodeBindingSQL},
		{"updateWorkspaceBindingSQL", updateWorkspaceBindingSQL},
		{"grantNodeMemberInsertSQL", grantNodeMemberInsertSQL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if db.IsReadOnlySQL(tc.sql) {
				t.Fatalf("expected %s to route to write pool (IsReadOnlySQL=false), got true", tc.name)
			}
		})
	}

	// Verify GrantNodeMember write + readback both execute on the same transaction handle.
	wsID, nodeID, userID, actorID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now().UTC()
	tx := &stubTxQuerier{
		rowsAffected: 1,
		memberDTO: ComputeNodeMemberDTO{
			ID: uuid.New(), WorkspaceID: wsID, NodeID: nodeID, UserID: userID,
			UserName: "Alice", UserEmail: "alice@example.com", AvatarColor: "#123456",
			GrantedBy: &actorID, CreatedAt: now,
		},
	}
	dto, created, err := grantNodeMemberInTx(context.Background(), tx, wsID, nodeID, userID, actorID)
	if err != nil {
		t.Fatalf("grantNodeMemberInTx returned error: %v", err)
	}
	if !created {
		t.Fatal("expected created=true when RowsAffected=1")
	}
	if dto.UserID != userID || dto.UserName != "Alice" {
		t.Fatalf("unexpected DTO from tx readback: %+v", dto)
	}
	if len(tx.execCalls) != 1 || tx.execCalls[0] != grantNodeMemberInsertSQL {
		t.Fatalf("expected insert SQL executed on tx, got %v", tx.execCalls)
	}
	if len(tx.queryRowCalls) != 1 || tx.queryRowCalls[0] != grantNodeMemberSelectSQL {
		t.Fatalf("expected readback SELECT executed on tx (write pool), got %v", tx.queryRowCalls)
	}

	txDup := &stubTxQuerier{rowsAffected: 0, memberDTO: tx.memberDTO}
	_, dupCreated, err := grantNodeMemberInTx(context.Background(), txDup, wsID, nodeID, userID, actorID)
	if err != nil || dupCreated {
		t.Fatalf("expected idempotent conflict created=false err=nil, got created=%v err=%v", dupCreated, err)
	}

	// Verify local avatar resolves signed avatar_url and unset/mismatched S3 gracefully return "".
	txLocal := &stubTxQuerier{
		rowsAffected:  1,
		memberDTO:     tx.memberDTO,
		avatarBackend: "local",
		avatarKey:     "avatars/" + userID.String() + "/av1.png",
		avatarCT:      "image/png",
	}
	dtoLocal, _, err := grantNodeMemberInTxWithAvatar(context.Background(), txLocal, wsID, nodeID, userID, actorID, nil, "test-secret")
	if err != nil {
		t.Fatalf("grantNodeMemberInTxWithAvatar local error: %v", err)
	}
	if dtoLocal.AvatarURL == "" {
		t.Fatal("expected non-empty signed avatar_url for local avatar")
	}

	txMismatch := &stubTxQuerier{
		rowsAffected:  1,
		memberDTO:     tx.memberDTO,
		avatarBackend: "s3",
		avatarBucket:  "other-bucket",
		avatarKey:     "avatars/" + userID.String() + "/av2.png",
		avatarCT:      "image/png",
	}
	dtoMismatch, _, err := grantNodeMemberInTxWithAvatar(context.Background(), txMismatch, wsID, nodeID, userID, actorID, newFakeStorage(false), "test-secret")
	if err != nil {
		t.Fatalf("expected no error on S3 bucket mismatch avatar: %v", err)
	}
	if dtoMismatch.AvatarURL != "" {
		t.Fatalf("expected empty avatar_url on S3 bucket mismatch, got %q", dtoMismatch.AvatarURL)
	}
}

func TestUpdateNodeComputeConfig(t *testing.T) {
	origOwner := isInstanceOwnerFn
	origRPC := callNodeRPCFn
	defer func() {
		isInstanceOwnerFn = origOwner
		callNodeRPCFn = origRPC
	}()

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/config", h.UpdateNodeComputeConfig)

	makeReq := func(body string, kind string) *http.Request {
		req := httptest.NewRequest(http.MethodPatch, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/config", strings.NewReader(body))
		return req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: kind}))
	}

	// Non-sysadmin rejected
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, makeReq(`{"global_max_concurrency":4}`, auth.AuthCookie))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ADMIN_REQUIRED") {
		t.Fatalf("expected 403 ADMIN_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
	}

	// PAT rejected
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return true, nil }
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, makeReq(`{"global_max_concurrency":4}`, auth.AuthPAT))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
		t.Fatalf("expected 403 SESSION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
	}

	// Missing field and out-of-range values rejected
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing", `{}`},
		{"too_low", `{"global_max_concurrency":0}`},
		{"too_high", `{"global_max_concurrency":65}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, makeReq(tc.body, auth.AuthCookie))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_GLOBAL_MAX_CONCURRENCY") {
				t.Fatalf("expected 400 INVALID_GLOBAL_MAX_CONCURRENCY, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Successful RPC forwarding
	var gotOp string
	var gotConc float64
	callNodeRPCFn = func(_ *Handler, _ context.Context, gotNode uuid.UUID, op string, payload any, _ time.Duration) (node.RPCResponse, error) {
		if gotNode != nodeID {
			t.Fatalf("unexpected node id: %s", gotNode)
		}
		gotOp = op
		if m, ok := payload.(map[string]any); ok {
			if v, ok := m["global_max_concurrency"].(int); ok {
				gotConc = float64(v)
			}
		}
		return node.RPCResponse{OK: true, Payload: json.RawMessage(`{"global_max_concurrency":4}`)}, nil
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, makeReq(`{"global_max_concurrency":4}`, auth.AuthCookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotOp != "compute.config_update" || gotConc != 4 {
		t.Fatalf("unexpected RPC call: op=%q conc=%v", gotOp, gotConc)
	}
	if !strings.Contains(rec.Body.String(), `"global_max_concurrency":4`) {
		t.Fatalf("unexpected response body: %s", rec.Body.String())
	}
}
