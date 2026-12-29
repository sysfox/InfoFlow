//go:build integration

package integration_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestWorkspaceRBACOwnerReassignmentAndCrossTenantIsolation(t *testing.T) {
	env := newTestEnv(t, withAllowRegistration(true))
	owner := env.setupOwner(t, "owner@acme.test", "Owner", "StrongPass!123", "Acme Main")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// Create a public project and a private project.
	var pubProj, privProj struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects", map[string]any{
		"name":       "Public App",
		"identifier": "PUB",
		"is_private": false,
	}, &pubProj)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects", map[string]any{
		"name":       "Secret Ops",
		"identifier": "SEC",
		"is_private": true,
	}, &privProj)

	// Invite admin, member, viewer-member, and guest (guest assigned only to pubProj).
	adminClient, adminID := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "admin@acme.test", "Admin", "StrongPass!123", auth.RoleAdmin, nil)
	memberClient, memberID := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "member@acme.test", "Member", "StrongPass!123", auth.RoleMember, nil)
	viewerClient, viewerID := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "viewer@acme.test", "Viewer", "StrongPass!123", auth.RoleMember, nil)
	guestClient, _ := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "guest@acme.test", "Guest", "StrongPass!123", auth.RoleGuest, []uuid.UUID{pubProj.ID})

	// Set viewerClient to explicit project viewer role on pubProj.
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/members", map[string]any{
		"user_id": viewerID,
		"role":    auth.ProjectRoleViewer,
	}, nil)

	// Private project visibility: admin sees it; uninvited member & guest get 404.
	adminClient.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/projects/"+privProj.ID.String(), nil, nil)
	memberClient.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath+"/projects/"+privProj.ID.String(), nil)
	guestClient.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath+"/projects/"+privProj.ID.String(), nil)

	// Guest can read assigned public project, sees only self in workspace members, cannot mutate issues/projects/pages.
	guestClient.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/projects/"+pubProj.ID.String(), nil, nil)
	var guestVisibleMembers []struct {
		UserID uuid.UUID `json:"user_id"`
	}
	guestClient.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/members", nil, &guestVisibleMembers)
	if len(guestVisibleMembers) != 1 {
		t.Fatalf("guest should only see self in members list, got %d", len(guestVisibleMembers))
	}
	guestClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPost, wsPath+"/projects", map[string]any{
		"name": "Guest Proj", "identifier": "GST",
	})
	guestClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/issues", map[string]any{
		"title": "Guest issue",
	})
	guestClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPost, wsPath+"/pages", map[string]any{
		"title": "Guest page",
	})

	// Viewer can read pubProj but cannot create issues.
	viewerClient.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/projects/"+pubProj.ID.String()+"/issues", nil, nil)
	viewerClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/issues", map[string]any{
		"title": "Viewer issue",
	})

	// Member creates an issue and a comment, then is demoted to viewer and blocked from editing own comment!
	var iss struct {
		ID uuid.UUID `json:"id"`
	}
	memberClient.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/issues", map[string]any{
		"title": "Member issue",
	}, &iss)
	var cmt struct {
		ID uuid.UUID `json:"id"`
	}
	memberClient.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/issues/"+iss.ID.String()+"/comments", map[string]any{
		"body": "Initial member comment",
	}, &cmt)
	// Member can edit own comment while member.
	memberClient.mustJSON(t, http.StatusOK, http.MethodPatch, wsPath+"/projects/"+pubProj.ID.String()+"/issues/"+iss.ID.String()+"/comments/"+cmt.ID.String(), map[string]any{
		"body": "Updated by member",
	}, nil)
	// Demote member to project viewer -> editing own comment is now blocked!
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+pubProj.ID.String()+"/members", map[string]any{
		"user_id": memberID,
		"role":    auth.ProjectRoleViewer,
	}, nil)
	memberClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPatch,
		wsPath+"/projects/"+pubProj.ID.String()+"/issues/"+iss.ID.String()+"/comments/"+cmt.ID.String(),
		map[string]any{"body": "Should fail after demotion"})
	// Admin can still edit another user's comment.
	adminClient.mustJSON(t, http.StatusOK, http.MethodPatch,
		wsPath+"/projects/"+pubProj.ID.String()+"/issues/"+iss.ID.String()+"/comments/"+cmt.ID.String(),
		map[string]any{"body": "Moderated by admin"}, nil)

	// Admin cannot promote someone to owner or modify owner.
	adminClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPatch, wsPath+"/members/"+memberID.String(), map[string]any{"role": auth.RoleOwner})
	adminClient.expectError(t, http.StatusForbidden, "FORBIDDEN", http.MethodPatch, wsPath+"/members/"+owner.UserID.String(), map[string]any{"role": auth.RoleMember})

	// Last owner cannot be demoted or removed.
	owner.Client.expectError(t, http.StatusConflict, "LAST_OWNER", http.MethodPatch, wsPath+"/members/"+owner.UserID.String(), map[string]any{"role": auth.RoleAdmin})
	owner.Client.expectError(t, http.StatusConflict, "LAST_OWNER", http.MethodDelete, wsPath+"/members/"+owner.UserID.String(), nil)

	// Promote admin to second owner, then demote original owner -> workspaces.owner_id automatically reassigned to adminID!
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, wsPath+"/members/"+adminID.String(), map[string]any{"role": auth.RoleOwner}, nil)
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, wsPath+"/members/"+owner.UserID.String(), map[string]any{"role": auth.RoleAdmin}, nil)

	var wsAfterDemote struct {
		OwnerID uuid.UUID `json:"owner_id"`
	}
	adminClient.mustJSON(t, http.StatusOK, http.MethodGet, wsPath, nil, &wsAfterDemote)
	if wsAfterDemote.OwnerID != adminID {
		t.Fatalf("workspaces.owner_id after owner demotion = %s, want %s", wsAfterDemote.OwnerID, adminID)
	}

	// Re-promote original owner and remove current owner (adminID) -> workspaces.owner_id reassigned back to owner.UserID!
	adminClient.mustJSON(t, http.StatusOK, http.MethodPatch, wsPath+"/members/"+owner.UserID.String(), map[string]any{"role": auth.RoleOwner}, nil)
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, wsPath+"/members/"+adminID.String(), nil, nil)

	var wsAfterRemove struct {
		OwnerID uuid.UUID `json:"owner_id"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath, nil, &wsAfterRemove)
	if wsAfterRemove.OwnerID != owner.UserID {
		t.Fatalf("workspaces.owner_id after owner removal = %s, want %s", wsAfterRemove.OwnerID, owner.UserID)
	}

	// Cross-workspace IDOR isolation: a user registered in a separate workspace cannot access Acme resources.
	outsider := env.newClient()
	outsider.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "outsider@other.test",
		"name":     "Outsider",
		"password": "StrongPass!123",
	}, nil)
	outsider.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Other Org",
	}, nil)

	outsider.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath, nil)
	outsider.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath+"/projects/"+pubProj.ID.String(), nil)
	outsider.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath+"/projects/"+pubProj.ID.String()+"/issues/"+iss.ID.String(), nil)
	outsider.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, wsPath+"/search?q=Member", nil)
}

func TestEndToEndPMWorkflow_ProjectsIssuesCyclesModulesPagesAttachmentsSearch(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "pm@infoflow.test", "PM Owner", "StrongPass!123", "Product HQ")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// 1. Project + States + Labels
	var proj struct {
		ID         uuid.UUID `json:"id"`
		Identifier string    `json:"identifier"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects", map[string]any{
		"name":        "Core Platform",
		"identifier":  "CORE",
		"description": "Backend platform",
	}, &proj)
	projPath := wsPath + "/projects/" + proj.ID.String()

	var states []struct {
		ID         uuid.UUID `json:"id"`
		Name       string    `json:"name"`
		StateGroup string    `json:"state_group"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, projPath+"/states", nil, &states)
	if len(states) != 5 {
		t.Fatalf("expected 5 default states, got %d", len(states))
	}

	var customState struct {
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/states", map[string]any{
		"name":        "QA Review",
		"state_group": "started",
		"color":       "#8b5cf6",
	}, &customState)

	var label struct {
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/labels", map[string]any{
		"name":  "backend",
		"color": "#3f76ff",
	}, &label)

	// 2. Issues CRUD, filtering, move ordering, parent-cycle rejection, activities
	type issueDTO struct {
		ID         uuid.UUID `json:"id"`
		Identifier string    `json:"identifier"`
		Title      string    `json:"title"`
		StateID    uuid.UUID `json:"state_id"`
		Position   string    `json:"position"`
	}
	var issA, issB, issC issueDTO
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/issues", map[string]any{
		"title":       "Implement quantum search indexer",
		"description": "Full text indexing pipeline",
		"state_id":    states[1].ID,
		"priority":    "high",
		"label_ids":   []uuid.UUID{label.ID},
	}, &issA)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/issues", map[string]any{
		"title":    "Second backlog task",
		"state_id": states[1].ID,
		"priority": "medium",
	}, &issB)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/issues", map[string]any{
		"title":    "Third backlog task",
		"state_id": states[1].ID,
		"priority": "low",
	}, &issC)

	// Filter by priority & label.
	var filtered []issueDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, projPath+"/issues?priority=high&label_id="+label.ID.String(), nil, &filtered)
	if len(filtered) != 1 || filtered[0].ID != issA.ID {
		t.Fatalf("filtered issues = %+v, want only %s", filtered, issA.ID)
	}

	// Move issC strictly between issA and issB in states[1].
	var moved struct {
		ID       uuid.UUID `json:"id"`
		StateID  uuid.UUID `json:"state_id"`
		Position string    `json:"position"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, projPath+"/issues/"+issC.ID.String()+"/move", map[string]any{
		"state_id":        states[1].ID,
		"after_issue_id":  issA.ID,
		"before_issue_id": issB.ID,
	}, &moved)
	if !(issA.Position < moved.Position && moved.Position < issB.Position) {
		t.Fatalf("expected pos(A) < pos(C) < pos(B), got A=%q C=%q B=%q", issA.Position, moved.Position, issB.Position)
	}

	var ordered []issueDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, projPath+"/issues?state_id="+states[1].ID.String(), nil, &ordered)
	if len(ordered) != 3 || ordered[0].ID != issA.ID || ordered[1].ID != issC.ID || ordered[2].ID != issB.ID {
		t.Fatalf("expected order [A, C, B], got [%s, %s, %s]", ordered[0].ID, ordered[1].ID, ordered[2].ID)
	}

	// Move issC to customState -> state.changed activity recorded; deleting customState without target returns 409 STATE_IN_USE.
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, projPath+"/issues/"+issC.ID.String()+"/move", map[string]any{
		"state_id": customState.ID,
	}, nil)
	owner.Client.expectError(t, http.StatusConflict, "STATE_IN_USE", http.MethodDelete, projPath+"/states/"+customState.ID.String(), nil)
	// Deleting with target_state_id migrates issC cleanly.
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, projPath+"/states/"+customState.ID.String()+"?target_state_id="+states[2].ID.String(), nil, nil)

	var activities []struct {
		Action string `json:"action"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, projPath+"/issues/"+issC.ID.String()+"/activities", nil, &activities)
	hasStateChanged := false
	for _, act := range activities {
		if act.Action == "state.changed" {
			hasStateChanged = true
		}
	}
	if !hasStateChanged {
		t.Fatalf("expected state.changed activity for moved issue, got %+v", activities)
	}

	// Issue parent-cycle rejection: A -> B -> C, then attempt A.parent = C -> 400 PARENT_CYCLE.
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, projPath+"/issues/"+issB.ID.String(), map[string]any{"parent_id": issA.ID}, nil)
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, projPath+"/issues/"+issC.ID.String(), map[string]any{"parent_id": issB.ID}, nil)
	owner.Client.expectError(t, http.StatusBadRequest, "PARENT_CYCLE", http.MethodPatch, projPath+"/issues/"+issA.ID.String(), map[string]any{"parent_id": issC.ID})
	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_PARENT", http.MethodPatch, projPath+"/issues/"+issA.ID.String(), map[string]any{"parent_id": issA.ID})

	// 3. Cycles CRUD + attach/detach
	var cyc struct {
		ID          uuid.UUID `json:"id"`
		TotalIssues int64     `json:"total_issues"`
		Status      string    `json:"status"`
	}
	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_DATE_RANGE", http.MethodPost, projPath+"/cycles", map[string]any{
		"name": "Bad Dates", "start_date": "2026-05-10", "end_date": "2026-05-01",
	})
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/cycles", map[string]any{
		"name": "Sprint 1", "start_date": "2026-05-01", "end_date": "2026-05-14", "status": "active",
	}, &cyc)
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, projPath+"/cycles/"+cyc.ID.String()+"/issues/"+issA.ID.String(), nil, &cyc)
	if cyc.TotalIssues != 1 {
		t.Fatalf("cycle total_issues after attach = %d, want 1", cyc.TotalIssues)
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, projPath+"/cycles/"+cyc.ID.String(), map[string]any{
		"status": "completed",
	}, &cyc)
	if cyc.Status != "completed" {
		t.Fatalf("cycle status = %q, want completed", cyc.Status)
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodDelete, projPath+"/cycles/"+cyc.ID.String()+"/issues/"+issA.ID.String(), nil, &cyc)
	if cyc.TotalIssues != 0 {
		t.Fatalf("cycle total_issues after detach = %d, want 0", cyc.TotalIssues)
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodDelete, projPath+"/cycles/"+cyc.ID.String(), nil, nil)

	// 4. Modules CRUD + attach/detach + lead validation
	var mod struct {
		ID          uuid.UUID `json:"id"`
		TotalIssues int64     `json:"total_issues"`
	}
	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_LEAD", http.MethodPost, projPath+"/modules", map[string]any{
		"name": "Bad Lead", "lead_id": uuid.New(),
	})
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, projPath+"/modules", map[string]any{
		"name": "Search Module", "status": "in_progress", "lead_id": owner.UserID,
		"start_date": "2026-05-01", "target_date": "2026-06-01",
	}, &mod)
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, projPath+"/modules/"+mod.ID.String()+"/issues/"+issA.ID.String(), nil, &mod)
	if mod.TotalIssues != 1 {
		t.Fatalf("module total_issues after attach = %d, want 1", mod.TotalIssues)
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodDelete, projPath+"/modules/"+mod.ID.String()+"/issues/"+issA.ID.String(), nil, &mod)
	if mod.TotalIssues != 0 {
		t.Fatalf("module total_issues after detach = %d, want 0", mod.TotalIssues)
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodDelete, projPath+"/modules/"+mod.ID.String(), nil, nil)

	// 5. Pages hierarchy + parent-cycle rejection + lock
	var p1, p2, p3 struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/pages", map[string]any{
		"title":   "Quantum Architecture Guide",
		"content": "Design notes for quantum search indexing.",
	}, &p1)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/pages", map[string]any{
		"title":     "Child Spec",
		"parent_id": p1.ID,
		"content":   "Details",
	}, &p2)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/pages", map[string]any{
		"title":     "Grandchild Spec",
		"parent_id": p2.ID,
		"content":   "Deep details",
	}, &p3)
	// Attempt cycle p1 -> p3 -> p2 -> p1.
	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_PARENT", http.MethodPatch, wsPath+"/pages/"+p1.ID.String(), map[string]any{
		"parent_id": p3.ID.String(),
	})

	// 6. Attachments: upload, signed URL download, tampered signature rejection, active-markup neutralization, delete + file cleanup
	payload := []byte("<html><body><script>alert(1)</script>quantum report</body></html>")
	upStatus, upEnv := owner.Client.doMultipart(
		t, http.MethodPost, wsPath+"/attachments",
		map[string]string{"issue_id": issA.ID.String()},
		"file", "report.html", "text/html", payload,
	)
	if upStatus != http.StatusCreated {
		t.Fatalf("attachment upload status = %d, error=%+v", upStatus, upEnv.Error)
	}
	var att struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, projPath+"/issues/"+issA.ID.String(), nil, &struct {
		Attachments *[]struct {
			ID uuid.UUID `json:"id"`
		} `json:"attachments"`
	}{})
	// Parse attachment ID from upload response.
	if err := func() error {
		var tmp struct {
			ID uuid.UUID `json:"id"`
		}
		if err := jsonUnmarshal(upEnv.Data, &tmp); err != nil {
			return err
		}
		att.ID = tmp.ID
		return nil
	}(); err != nil {
		t.Fatalf("parse attachment ID: %v", err)
	}

	// Verify file exists in uploadDir.
	beforeFiles, err := os.ReadDir(env.uploadDir)
	if err != nil || len(beforeFiles) != 1 {
		t.Fatalf("expected 1 uploaded file on disk, got len=%d err=%v", len(beforeFiles), err)
	}
	storedPath := filepath.Join(env.uploadDir, beforeFiles[0].Name())

	// Sign and download anonymously.
	var signRes struct {
		URL string `json:"url"`
		Exp int64  `json:"exp"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, wsPath+"/attachments/"+att.ID.String()+"/sign", nil, &signRes)

	anon := env.newClient()
	dlResp, dlBytes := anon.do(t, http.MethodGet, signRes.URL, nil, nil)
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("signed download status = %d, want 200", dlResp.StatusCode)
	}
	if string(dlBytes) != string(payload) {
		t.Fatalf("downloaded bytes mismatch: got %q", string(dlBytes))
	}
	if ct := dlResp.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("expected active markup HTML neutralized to application/octet-stream, got %q", ct)
	}
	if cd := dlResp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("expected attachment Content-Disposition, got %q", cd)
	}

	// Tampered signature must be rejected with 401 when anonymous.
	tamperedURL := signRes.URL[:len(signRes.URL)-4] + "0000"
	anon.expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, tamperedURL, nil)

	// Delete attachment removes DB record AND physical file from disk.
	owner.Client.mustJSON(t, http.StatusOK, http.MethodDelete, wsPath+"/attachments/"+att.ID.String(), nil, nil)
	if _, err := os.Stat(storedPath); !os.IsNotExist(err) {
		t.Fatalf("expected storage file %s to be deleted, stat err=%v", storedPath, err)
	}

	// 7. Global Search finds both matching issue and matching page.
	var searchRes struct {
		Issues []struct {
			ID uuid.UUID `json:"id"`
		} `json:"issues"`
		Pages []struct {
			ID      uuid.UUID `json:"id"`
			Snippet string    `json:"snippet"`
		} `json:"pages"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/search?q=quantum", nil, &searchRes)
	if len(searchRes.Issues) != 1 || searchRes.Issues[0].ID != issA.ID {
		t.Fatalf("search issues = %+v, want [%s]", searchRes.Issues, issA.ID)
	}
	if len(searchRes.Pages) != 1 || searchRes.Pages[0].ID != p1.ID {
		t.Fatalf("search pages = %+v, want [%s]", searchRes.Pages, p1.ID)
	}
}
