package compute

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

func TestSignBundleUploadURLAndValidation(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	origActive := checkUserActiveFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
		checkUserActiveFn = origActive
	})

	wsID := uuid.New()
	otherWS := uuid.New()
	nodeID := uuid.New()
	otherNode := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	allowMCP := true
	allowMCPSubmit := true
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{
			ID:             uuid.New(),
			NodeID:         nodeID,
			WorkspaceID:    wsID,
			Enabled:        true,
			AllowMCP:       allowMCP,
			AllowMCPSubmit: allowMCPSubmit,
			StorageQuotaGB: 10,
		}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	userActive := true
	checkUserActiveFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (bool, error) {
		return userActive, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{
		SigningSecret: "test-secret",
		PublicURL:     "https://infoflow.example.com",
		MaxBundleMB:   10,
	})
	r := chi.NewRouter()
	r.Put("/api/v1/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed", h.ServeSignedBundleUpload)
	r.Post("/api/v1/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed", h.ServeSignedBundleUpload)

	// Invalid extension and oversized sizeHint are rejected at signing time.
	if _, _, _, err := h.SignBundleUploadURL(wsID, nodeID, userID, "payload.exe", 10); err == nil {
		t.Fatal("expected error for invalid bundle extension")
	}
	if _, _, _, err := h.SignBundleUploadURL(wsID, nodeID, userID, "big.zip", (10<<20)+1); err == nil {
		t.Fatal("expected error for oversized sizeHint")
	} else {
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 PAYLOAD_TOO_LARGE, got %v", err)
		}
	}

	signedURL, safeName, exp, err := h.SignBundleUploadURL(wsID, nodeID, userID, "../dir/project.zip", 1024)
	if err != nil {
		t.Fatalf("SignBundleUploadURL error: %v", err)
	}
	if safeName != "project.zip" {
		t.Fatalf("safeName = %q, want project.zip", safeName)
	}
	if !strings.HasPrefix(signedURL, "https://infoflow.example.com/api/v1/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/bundles/signed?token=") {
		t.Fatalf("unexpected signedURL: %s", signedURL)
	}
	if time.Until(exp) <= 10*time.Minute {
		t.Fatalf("expected ~15m TTL, got %v", time.Until(exp))
	}

	parsed, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse signedURL: %v", err)
	}
	query := "?token=" + url.QueryEscape(parsed.Query().Get("token"))
	basePath := "/api/v1/workspaces/" + wsID.String() + "/compute/nodes/" + nodeID.String() + "/bundles/signed"

	// Wrong HTTP method -> 405.
	reqGet := httptest.NewRequest(http.MethodGet, basePath+query, nil)
	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", recGet.Code)
	}

	// Tampered signature -> 403.
	reqBadSig := httptest.NewRequest(http.MethodPut, basePath+"?token="+url.QueryEscape(parsed.Query().Get("token")+"aa"), bytes.NewReader([]byte("x")))
	recBadSig := httptest.NewRecorder()
	r.ServeHTTP(recBadSig, reqBadSig)
	if recBadSig.Code != http.StatusForbidden {
		t.Fatalf("tampered token status = %d, want 403", recBadSig.Code)
	}

	// Workspace / node mismatch -> 403.
	for _, mismatchPath := range []string{
		"/api/v1/workspaces/" + otherWS.String() + "/compute/nodes/" + nodeID.String() + "/bundles/signed" + query,
		"/api/v1/workspaces/" + wsID.String() + "/compute/nodes/" + otherNode.String() + "/bundles/signed" + query,
	} {
		reqMis := httptest.NewRequest(http.MethodPut, mismatchPath, bytes.NewReader([]byte("x")))
		recMis := httptest.NewRecorder()
		r.ServeHTTP(recMis, reqMis)
		if recMis.Code != http.StatusForbidden {
			t.Fatalf("mismatch path %s status = %d, want 403", mismatchPath, recMis.Code)
		}
	}

	// Disabled user -> 403 USER_DISABLED.
	userActive = false
	reqDis := httptest.NewRequest(http.MethodPut, basePath+query, bytes.NewReader([]byte("x")))
	recDis := httptest.NewRecorder()
	r.ServeHTTP(recDis, reqDis)
	if recDis.Code != http.StatusForbidden || !strings.Contains(recDis.Body.String(), "USER_DISABLED") {
		t.Fatalf("disabled user status=%d body=%s, want 403 USER_DISABLED", recDis.Code, recDis.Body.String())
	}
	userActive = true

	// allow_mcp=false -> 403 MCP_DISABLED.
	allowMCP = false
	reqNoMCP := httptest.NewRequest(http.MethodPut, basePath+query, bytes.NewReader([]byte("x")))
	recNoMCP := httptest.NewRecorder()
	r.ServeHTTP(recNoMCP, reqNoMCP)
	if recNoMCP.Code != http.StatusForbidden || !strings.Contains(recNoMCP.Body.String(), "MCP_DISABLED") {
		t.Fatalf("allow_mcp=false status=%d body=%s, want 403 MCP_DISABLED", recNoMCP.Code, recNoMCP.Body.String())
	}
	allowMCP = true

	// allow_mcp_submit=false -> 403 MCP_SUBMIT_DISABLED.
	allowMCPSubmit = false
	reqNoSub := httptest.NewRequest(http.MethodPut, basePath+query, bytes.NewReader([]byte("x")))
	recNoSub := httptest.NewRecorder()
	r.ServeHTTP(recNoSub, reqNoSub)
	if recNoSub.Code != http.StatusForbidden || !strings.Contains(recNoSub.Body.String(), "MCP_SUBMIT_DISABLED") {
		t.Fatalf("allow_mcp_submit=false status=%d body=%s, want 403 MCP_SUBMIT_DISABLED", recNoSub.Code, recNoSub.Body.String())
	}
	allowMCPSubmit = true

	// Offline node -> 503 NODE_OFFLINE with Referrer-Policy: no-referrer and Cache-Control: no-store.
	reqOff := httptest.NewRequest(http.MethodPut, basePath+query, bytes.NewReader([]byte("x")))
	recOff := httptest.NewRecorder()
	r.ServeHTTP(recOff, reqOff)
	if recOff.Code != http.StatusServiceUnavailable || !strings.Contains(recOff.Body.String(), "NODE_OFFLINE") {
		t.Fatalf("offline node status=%d body=%s, want 503 NODE_OFFLINE", recOff.Code, recOff.Body.String())
	}
	if recOff.Header().Get("Referrer-Policy") != "no-referrer" || recOff.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers: %v", recOff.Header())
	}

	// Single-use nonce claim blocks replay until released.
	tok, err := h.verifySignedBundleUploadToken(parsed.Query().Get("token"))
	if err != nil {
		t.Fatalf("verify token: %v", err)
	}
	if !h.claimBundleUploadNonce(tok.Nonce, tok.ExpiresNano) {
		t.Fatal("first nonce claim should succeed")
	}
	if h.claimBundleUploadNonce(tok.Nonce, tok.ExpiresNano) {
		t.Fatal("second nonce claim should fail")
	}
	h.releaseBundleUploadNonce(tok.Nonce)
	if !h.claimBundleUploadNonce(tok.Nonce, tok.ExpiresNano) {
		t.Fatal("nonce claim after release should succeed")
	}
}
