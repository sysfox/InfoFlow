//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

func jsonUnmarshal(raw []byte, dst any) error {
	return json.Unmarshal(raw, dst)
}

func TestRealtimeSSEDeliveryAndWorkspaceDeletion(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "sse@infoflow.test", "SSE Owner", "StrongPass!123", "Realtime WS")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	stream := env.openSSE(t, owner.Client, wsPath+"/events")

	// 1. Live issue.created event.
	var iss struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost,
		wsPath+"/projects/"+owner.DefaultProjectID.String()+"/issues",
		map[string]any{"title": "SSE Test Issue"}, &iss)

	ev1 := stream.NextEvent(t, 5*time.Second)
	if ev1.Name != "update" {
		t.Fatalf("event name = %q, want update", ev1.Name)
	}
	var payload1 realtime.Event
	if err := json.Unmarshal([]byte(ev1.Data), &payload1); err != nil {
		t.Fatalf("unmarshal event 1: %v", err)
	}
	if payload1.Type != "issue.created" || payload1.EntityID == nil || *payload1.EntityID != iss.ID {
		t.Fatalf("unexpected issue event: %+v", payload1)
	}

	// 2. Live page.created event.
	var pg struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/pages", map[string]any{
		"title": "SSE Page", "content": "Live docs",
	}, &pg)

	ev2 := stream.NextEvent(t, 5*time.Second)
	var payload2 realtime.Event
	if err := json.Unmarshal([]byte(ev2.Data), &payload2); err != nil {
		t.Fatalf("unmarshal event 2: %v", err)
	}
	if payload2.Type != "page.created" || payload2.EntityID == nil || *payload2.EntityID != pg.ID {
		t.Fatalf("unexpected page event: %+v", payload2)
	}

	// 3. Live workspace.deleted event closes the stream cleanly.
	var secondWS struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Ephemeral WS",
	}, &secondWS)

	ws2Stream := env.openSSE(t, owner.Client, "/api/v1/workspaces/"+secondWS.ID.String()+"/events")
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, "/api/v1/workspaces/"+secondWS.ID.String(), nil, nil)

	evDel := ws2Stream.NextEvent(t, 5*time.Second)
	var payloadDel realtime.Event
	if err := json.Unmarshal([]byte(evDel.Data), &payloadDel); err != nil {
		t.Fatalf("unmarshal workspace.deleted: %v", err)
	}
	if payloadDel.Type != "workspace.deleted" || payloadDel.WorkspaceID != secondWS.ID {
		t.Fatalf("unexpected delete event: %+v", payloadDel)
	}
	ws2Stream.WaitClosed(t, 5*time.Second)
}

func TestRealtimeSSEGuestFiltering(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "owner@infoflow.test", "Owner", "StrongPass!123", "Filter WS")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// Create one assigned project (projAllowed) and one private project (projHidden).
	var projAllowed, projHidden struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects", map[string]any{
		"name": "Allowed", "identifier": "ALW",
	}, &projAllowed)
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects", map[string]any{
		"name": "Hidden", "identifier": "HID", "is_private": true,
	}, &projHidden)

	// Invite a regular member (so we can emit member.updated for someone other than guest) and a guest assigned ONLY to projAllowed.
	_, otherMemberID := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "other@infoflow.test", "Other", "StrongPass!123", auth.RoleMember, nil)
	guestClient, _ := env.inviteNewUser(t, owner.Client, owner.WorkspaceID, "guest@infoflow.test", "Guest", "StrongPass!123", auth.RoleGuest, []uuid.UUID{projAllowed.ID})

	guestStream := env.openSSE(t, guestClient, wsPath+"/events")

	// Emit restricted events that guest MUST NOT observe:
	// (a) workspace-level page.created
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/pages", map[string]any{
		"title": "Internal Wiki", "content": "Secret",
	}, nil)
	// (b) another member's member.updated
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPatch, wsPath+"/members/"+otherMemberID.String(), map[string]any{
		"role": auth.RoleAdmin,
	}, nil)
	// (c) node.enrolled
	var authCode struct {
		Code string `json:"code"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{
		"label": "guest-filter-node",
	}, &authCode)
	env.newClient().mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": authCode.Code,
		"name":      "secret-node-1",
		"hostname":  "secret-node-1",
		"arch":      "amd64",
	}, nil)
	// (d) issue in unassigned hidden project
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+projHidden.ID.String()+"/issues", map[string]any{
		"title": "Secret Issue",
	}, nil)

	// Now emit an ALLOWED issue in projAllowed as our deterministic fence event.
	var allowedIssue struct {
		ID uuid.UUID `json:"id"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/projects/"+projAllowed.ID.String()+"/issues", map[string]any{
		"title": "Visible Guest Issue",
	}, &allowedIssue)

	// The VERY FIRST update event the guest receives must be the allowed project issue — none of the restricted events!
	ev := guestStream.NextEvent(t, 5*time.Second)
	var payload realtime.Event
	if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
		t.Fatalf("unmarshal guest event: %v", err)
	}
	if payload.Type != "issue.created" || payload.ProjectID == nil || *payload.ProjectID != projAllowed.ID || payload.EntityID == nil || *payload.EntityID != allowedIssue.ID {
		t.Fatalf("guest received restricted or unexpected event: %+v", payload)
	}
}

func TestRealtimeSSESessionRevocation(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "revokesse@infoflow.test", "Revoke SSE", "StrongPass!123", "Revoke WS")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// Create a second interactive session for the same user.
	sessionClient := env.newClient()
	sessionClient.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "StrongPass!123",
	}, nil)
	rawCookie := sessionClient.sessionCookie()
	if rawCookie == nil {
		t.Fatal("expected session cookie")
	}

	// Open an active SSE stream on sessionClient.
	stream := env.openSSE(t, sessionClient, wsPath+"/events")

	// Revoke sessionClient's session via logout.
	sessionClient.mustJSON(t, http.StatusNoContent, http.MethodPost, "/api/v1/auth/logout", nil, nil)

	// 1. Reopening SSE with revoked cookie immediately fails with 401.
	env.newClient().expectError(t, http.StatusUnauthorized, "UNAUTHORIZED", http.MethodGet, wsPath+"/events", nil, map[string]string{
		"Cookie": auth.CookieName + "=" + rawCookie.Value,
	})

	// 2. Publishing a resync event triggers ServeSSE's refreshAndVerify(), which checks
	// PostgreSQL user_sessions and immediately terminates the stream for the revoked session.
	env.broker.Publish(context.Background(), realtime.Event{
		Type:        "__resync__",
		WorkspaceID: owner.WorkspaceID,
	})
	stream.WaitClosed(t, 5*time.Second)
}
