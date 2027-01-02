package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

func newComputeLogArtifactTestRouter(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Get("/api/v1/agent/compute/transfers/{ticket}", h.ServeAgentTransfer)
	r.Put("/api/v1/agent/compute/transfers/{ticket}", h.ServeAgentTransfer)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/logs", h.GetJobLogs)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/logs/stream", h.StreamJobLogsSSE)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts", h.ListArtifacts)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/preview", h.PreviewArtifact)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/download", h.DownloadArtifact)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/archive", h.DownloadArtifactArchive)
	r.Get("/api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/signed", h.ServeSignedArtifactDownload)
	return r
}

func saveComputeTestHooks(t *testing.T) {
	t.Helper()
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	origLoadLog := loadJobForLogFn
	origLoadArt := loadJobForArtifactFn
	origActive := checkUserActiveFn
	origOnline := nodeIsOnlineFn
	origRPC := callNodeRPCFn
	origSend := sendNodeEnvelopeFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
		loadJobForLogFn = origLoadLog
		loadJobForArtifactFn = origLoadArt
		checkUserActiveFn = origActive
		nodeIsOnlineFn = origOnline
		callNodeRPCFn = origRPC
		sendNodeEnvelopeFn = origSend
	})
}

func TestStreamJobLogsRejectsForeignWorkspaceAndOtherMember(t *testing.T) {
	saveComputeTestHooks(t)

	wsA := uuid.New()
	wsB := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	submitter := uuid.New()
	otherMember := uuid.New()
	wsAAdmin := uuid.New()
	wsBAdmin := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, wsID, userID uuid.UUID) (string, error) {
		switch {
		case wsID == wsB && userID == wsBAdmin:
			return auth.RoleAdmin, nil
		case wsID == wsA && userID == wsAAdmin:
			return auth.RoleAdmin, nil
		case wsID == wsA && (userID == submitter || userID == otherMember):
			return auth.RoleMember, nil
		default:
			return "", httpx.NotFound("workspace not found")
		}
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, wsID, nID uuid.UUID) (WorkspaceBindingDTO, error) {
		if wsID == wsA && nID == nodeID {
			return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsA, Enabled: true}, nil
		}
		return WorkspaceBindingDTO{}, httpx.NotFound("compute node not found")
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, wsID, nID, userID uuid.UUID) (bool, error) {
		return wsID == wsA && nID == nodeID && (userID == submitter || userID == otherMember), nil
	}
	job := JobDTO{
		ID:          jobID,
		WorkspaceID: wsA,
		NodeID:      &nodeID,
		SubmittedBy: &submitter,
		Status:      "running",
	}
	loadJob := func(_ *Handler, _ context.Context, wsID, jID uuid.UUID) (JobDTO, error) {
		if wsID == wsA && jID == jobID {
			return job, nil
		}
		return JobDTO{}, httpx.NotFound("compute job not found")
	}
	loadJobForLogFn = loadJob
	loadJobForArtifactFn = loadJob
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "test-secret"})
	router := newComputeLogArtifactTestRouter(h)

	paths := []string{
		"/logs",
		"/logs/stream",
		"/artifacts",
		"/artifacts/preview?path=out.log",
		"/artifacts/download?path=out.log",
		"/artifacts/archive",
	}

	// Workspace B admin must get 404 on every log and artifact route of Workspace A job.
	for _, suffix := range paths {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsB.String()+"/compute/jobs/"+jobID.String()+suffix, nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: wsBAdmin, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Fatalf("wsB admin GET %s = %d, want 404 or 403 (body=%s)", suffix, rec.Code, rec.Body.String())
		}
		if rec.Code != http.StatusNotFound {
			t.Fatalf("wsB admin GET %s = %d, want 404 to hide foreign job existence", suffix, rec.Code)
		}
	}

	// Workspace A non-submitter member must get 403 on every log and artifact route.
	for _, suffix := range paths {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsA.String()+"/compute/jobs/"+jobID.String()+suffix, nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: otherMember, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("other member GET %s = %d, want 403 (body=%s)", suffix, rec.Code, rec.Body.String())
		}
	}

	// Submitter member and workspace A admin can stream live logs via SSE and stop cleanly on EOF.
	for _, tc := range []struct {
		name   string
		userID uuid.UUID
	}{
		{name: "submitter", userID: submitter},
		{name: "wsA_admin", userID: wsAAdmin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsA.String()+"/compute/jobs/"+jobID.String()+"/logs/stream", nil)
			req = req.WithContext(auth.ContextWithPrincipal(ctx, auth.Principal{UserID: tc.userID, AuthKind: auth.AuthPAT}))
			rec := httptest.NewRecorder()

			done := make(chan struct{})
			go func() {
				defer close(done)
				router.ServeHTTP(rec, req)
			}()

			// Wait deterministically for the SSE handler to register its subscriber.
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				h.LogHub().mu.Lock()
				hasSub := h.LogHub().streams[jobID] != nil && len(h.LogHub().streams[jobID].subs) > 0
				h.LogHub().mu.Unlock()
				if hasSub {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			h.LogHub().Publish(jobID, LogChunk{JobID: jobID, Stream: "stdout", Data: "epoch=1 reward=42\n"})
			h.LogHub().Publish(jobID, LogChunk{JobID: jobID, Stream: "system", EOF: true})

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("SSE handler did not exit after EOF chunk")
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("SSE status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
				t.Fatalf("Content-Type = %q, want text/event-stream", ct)
			}
			if !strings.Contains(rec.Body.String(), "epoch=1 reward=42") {
				t.Fatalf("expected SSE body to include log chunk, got: %s", rec.Body.String())
			}
		})
	}
}

func TestPreviewArtifactBlocksSVGAndHTML(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{
			ID:           jobID,
			WorkspaceID:  wsID,
			NodeID:       &nodeID,
			SubmittedBy:  &userID,
			Status:       "succeeded",
			OutputSubdir: "outputs",
		}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "preview-secret"})
	router := newComputeLogArtifactTestRouter(h)
	srv := httptest.NewServer(router)
	defer srv.Close()

	// Real 1x1 PNG bytes.
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	oversizedLog := bytes.Repeat([]byte("A"), (2<<20)+1)
	files := map[string][]byte{
		"plot.png":   pngBytes,
		"fake.png":   []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"),
		"train.log":  []byte("step=10 loss=0.123\n"),
		"huge.log":   oversizedLog,
		"xss.svg":    []byte("<svg onload=alert(1)/>"),
		"index.html": []byte("<html><script>alert(1)</script></html>"),
	}

	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		if env.Type != "compute.artifact_stream" {
			return nil
		}
		var payload struct {
			Path        string `json:"path"`
			TransferURL string `json:"transfer_url"`
		}
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return err
		}
		data := files[payload.Path]
		go func() {
			req, _ := http.NewRequest(http.MethodPut, srv.URL+payload.TransferURL, bytes.NewReader(data))
			resp, err := srv.Client().Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return nil
	}

	doPreview := func(p string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+"/artifacts/preview?path="+p, nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// .svg and .html MUST return 415 UNSUPPORTED_PREVIEW_TYPE.
	for _, blocked := range []string{"xss.svg", "index.html"} {
		rec := doPreview(blocked)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("preview %s status = %d, want 415 (body=%s)", blocked, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "UNSUPPORTED_PREVIEW_TYPE") {
			t.Fatalf("preview %s expected UNSUPPORTED_PREVIEW_TYPE, got: %s", blocked, rec.Body.String())
		}
	}

	// Spoofed .png containing SVG markup MUST return 415 UNSUPPORTED_PREVIEW_TYPE.
	recFakePNG := doPreview("fake.png")
	if recFakePNG.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("preview fake.png status = %d, want 415 (body=%s)", recFakePNG.Code, recFakePNG.Body.String())
	}

	// Valid .png passes with strict security headers.
	recPNG := doPreview("plot.png")
	if recPNG.Code != http.StatusOK {
		t.Fatalf("preview plot.png status = %d, want 200 (body=%s)", recPNG.Code, recPNG.Body.String())
	}
	if recPNG.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("plot.png missing X-Content-Type-Options: nosniff")
	}
	if recPNG.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("plot.png CSP = %q, want sandbox; default-src 'none'", recPNG.Header().Get("Content-Security-Policy"))
	}
	if !bytes.Equal(recPNG.Body.Bytes(), pngBytes) {
		t.Fatalf("plot.png body mismatch")
	}

	// Valid .log passes with strict security headers.
	recLog := doPreview("train.log")
	if recLog.Code != http.StatusOK {
		t.Fatalf("preview train.log status = %d, want 200 (body=%s)", recLog.Code, recLog.Body.String())
	}
	if recLog.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("train.log missing X-Content-Type-Options: nosniff")
	}
	if recLog.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("train.log CSP = %q, want sandbox; default-src 'none'", recLog.Header().Get("Content-Security-Policy"))
	}
	if recLog.Body.String() != "step=10 loss=0.123\n" {
		t.Fatalf("train.log body = %q", recLog.Body.String())
	}

	// Text > 2 MiB MUST return 413.
	recHuge := doPreview("huge.log")
	if recHuge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("preview huge.log status = %d, want 413 (body=%s)", recHuge.Code, recHuge.Body.String())
	}
}

func TestArtifactPurgedReturns410AndOfflineReturns503(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "purged-secret"})
	router := newComputeLogArtifactTestRouter(h)

	artifactPaths := []string{
		"/artifacts",
		"/artifacts/preview?path=out.log",
		"/artifacts/download?path=out.log",
		"/artifacts/archive",
	}

	// Purged artifacts MUST return 410 ARTIFACTS_PURGED even when node is offline.
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{
			ID:              jobID,
			WorkspaceID:     wsID,
			NodeID:          &nodeID,
			SubmittedBy:     &userID,
			Status:          "succeeded",
			ArtifactsPurged: true,
		}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return false }

	for _, suffix := range artifactPaths {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+suffix, nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "ARTIFACTS_PURGED") {
			t.Fatalf("purged GET %s = %d %s, want 410 ARTIFACTS_PURGED", suffix, rec.Code, rec.Body.String())
		}
	}

	// Non-purged artifacts on offline node MUST return 503 NODE_OFFLINE.
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{
			ID:              jobID,
			WorkspaceID:     wsID,
			NodeID:          &nodeID,
			SubmittedBy:     &userID,
			Status:          "succeeded",
			ArtifactsPurged: false,
		}, nil
	}
	for _, suffix := range artifactPaths {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+suffix, nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "NODE_OFFLINE") {
			t.Fatalf("offline GET %s = %d %s, want 503 NODE_OFFLINE", suffix, rec.Code, rec.Body.String())
		}
	}
}

func TestLogHubDropsGracefullyUnderSlowConsumer(t *testing.T) {
	hub := NewLogHub()
	jobID := uuid.New()

	ch, unsub := hub.Subscribe(jobID)
	defer unsub()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			hub.Publish(jobID, LogChunk{
				JobID:  jobID,
				Stream: "stdout",
				Data:   "line",
				Offset: int64(i),
			})
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("LogHub.Publish blocked under slow consumer")
	}

	var (
		received    int
		sawOverflow bool
		lastOffset  int64 = -1
	)
	for {
		select {
		case chunk := <-ch:
			received++
			if chunk.Overflow {
				sawOverflow = true
			} else {
				lastOffset = chunk.Offset
			}
		default:
			goto drained
		}
	}
drained:
	if received == 0 {
		t.Fatal("expected slow consumer to receive bounded chunks")
	}
	if !sawOverflow {
		t.Fatal("expected overflow marker when 200 chunks exceeded slow subscriber buffer")
	}
	if lastOffset != 199 {
		t.Fatalf("expected newest chunk offset=199 to be retained, got %d", lastOffset)
	}
}

func TestArtifactPathValidationRejectsTraversalAndBackslashes(t *testing.T) {
	badPaths := []string{
		"..",
		"../secret.txt",
		"a/../../etc/passwd",
		"/etc/passwd",
		`..\secret.txt`,
		`a\..\b`,
		`C:/Windows/win.ini`,
		"foo\x00bar.txt",
		"dir\nfile.log",
	}
	for _, p := range badPaths {
		if _, err := validateArtifactPath(p, true); err == nil {
			t.Fatalf("expected validateArtifactPath(%q) to fail", p)
		}
	}
	if _, err := validateArtifactPath("", false); err == nil {
		t.Fatal("expected empty path to fail when allowEmpty=false")
	}
	if got, err := validateArtifactPath("", true); err != nil || got != "" {
		t.Fatalf("expected empty path to succeed when allowEmpty=true, got %q err=%v", got, err)
	}
	if got, err := validateArtifactPath("plots/loss.png", false); err != nil || got != "plots/loss.png" {
		t.Fatalf("expected clean path plots/loss.png, got %q err=%v", got, err)
	}
}

func TestSignAndServeSignedArtifactDownload(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	otherWS := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	otherJob := uuid.New()
	userID := uuid.New()
	active := true

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, ws, u uuid.UUID) (string, error) {
		if ws == wsID && u == userID {
			return auth.RoleMember, nil
		}
		return "", httpx.NotFound("workspace not found")
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, ws, n uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: n, WorkspaceID: ws, Enabled: true, AllowMCP: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, ws, n, u uuid.UUID) (bool, error) {
		return ws == wsID && n == nodeID && u == userID, nil
	}
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, ws, j uuid.UUID) (JobDTO, error) {
		if ws == wsID && j == jobID {
			return JobDTO{ID: jobID, WorkspaceID: wsID, NodeID: &nodeID, SubmittedBy: &userID, Status: "succeeded"}, nil
		}
		return JobDTO{}, httpx.NotFound("compute job not found")
	}
	checkUserActiveFn = func(_ *Handler, _ context.Context, _ uuid.UUID) (bool, error) {
		return active, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "signed-dl-secret"})
	router := newComputeLogArtifactTestRouter(h)
	srv := httptest.NewServer(router)
	defer srv.Close()

	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		var payload struct {
			TransferURL string `json:"transfer_url"`
		}
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return err
		}
		go func() {
			req, _ := http.NewRequest(http.MethodPut, srv.URL+payload.TransferURL, bytes.NewReader([]byte("ckpt-bytes")))
			resp, err := srv.Client().Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return nil
	}

	signedURL, exp, err := h.SignArtifactDownloadURL(wsID, jobID, userID, "model.pt")
	if err != nil {
		t.Fatalf("SignArtifactDownloadURL failed: %v", err)
	}
	if time.Until(exp) <= 0 {
		t.Fatalf("expected future expiry, got %v", exp)
	}
	if strings.Contains(signedURL, "inf_pat_") {
		t.Fatalf("signed URL must never expose PAT: %s", signedURL)
	}

	// Valid signed URL streams attachment cleanly without auth cookie/PAT.
	req := httptest.NewRequest(http.MethodGet, signedURL, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed download status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("expected Content-Disposition: attachment, got %q", rec.Header().Get("Content-Disposition"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff")
	}
	if rec.Body.String() != "ckpt-bytes" {
		t.Fatalf("signed download body = %q, want ckpt-bytes", rec.Body.String())
	}

	// Tampered signature MUST fail with 403.
	tampered := signedURL + "0"
	recTampered := httptest.NewRecorder()
	router.ServeHTTP(recTampered, httptest.NewRequest(http.MethodGet, tampered, nil))
	if recTampered.Code != http.StatusForbidden {
		t.Fatalf("tampered signed URL status = %d, want 403", recTampered.Code)
	}

	// Cross-workspace or cross-job replay MUST fail with 403.
	tokenIdx := strings.Index(signedURL, "?token=")
	query := signedURL[tokenIdx:]
	for _, replayPath := range []string{
		"/api/v1/workspaces/" + otherWS.String() + "/compute/jobs/" + jobID.String() + "/artifacts/signed" + query,
		"/api/v1/workspaces/" + wsID.String() + "/compute/jobs/" + otherJob.String() + "/artifacts/signed" + query,
	} {
		recReplay := httptest.NewRecorder()
		router.ServeHTTP(recReplay, httptest.NewRequest(http.MethodGet, replayPath, nil))
		if recReplay.Code != http.StatusForbidden {
			t.Fatalf("replay %s status = %d, want 403", replayPath, recReplay.Code)
		}
	}

	// Disabled user MUST fail with 403.
	active = false
	recDisabled := httptest.NewRecorder()
	router.ServeHTTP(recDisabled, httptest.NewRequest(http.MethodGet, signedURL, nil))
	if recDisabled.Code != http.StatusForbidden {
		t.Fatalf("disabled user signed URL status = %d, want 403", recDisabled.Code)
	}
}

func TestReadArtifactTextRespectsMaxBytesAndWhitelist(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{ID: jobID, WorkspaceID: wsID, NodeID: &nodeID, SubmittedBy: &userID, Status: "succeeded"}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "read-text-secret"})
	router := newComputeLogArtifactTestRouter(h)
	srv := httptest.NewServer(router)
	defer srv.Close()

	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		var payload struct {
			TransferURL string `json:"transfer_url"`
		}
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return err
		}
		go func() {
			req, _ := http.NewRequest(http.MethodPut, srv.URL+payload.TransferURL, bytes.NewReader([]byte("a,b\n1,2\n3,4\n")))
			resp, err := srv.Client().Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return nil
	}

	got, err := h.ReadArtifactText(context.Background(), wsID, jobID, userID, "metrics.csv", 1024)
	if err != nil {
		t.Fatalf("ReadArtifactText failed: %v", err)
	}
	if got != "a,b\n1,2\n3,4\n" {
		t.Fatalf("ReadArtifactText = %q", got)
	}

	if _, err := h.ReadArtifactText(context.Background(), wsID, jobID, userID, "metrics.csv", 4); err == nil {
		t.Fatal("expected ReadArtifactText to reject content exceeding maxBytes")
	} else {
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 APIError, got %v", err)
		}
	}

	if _, err := h.ReadArtifactText(context.Background(), wsID, jobID, userID, "plot.svg", 1024); err == nil {
		t.Fatal("expected ReadArtifactText to block .svg")
	}
}

func TestGetJobLogsFallbackAndTailLimits(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "logs-secret"})
	router := newComputeLogArtifactTestRouter(h)

	// Terminal job reads log_tail and respects tail_lines.
	loadJobForLogFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{
			ID:          jobID,
			WorkspaceID: wsID,
			NodeID:      &nodeID,
			SubmittedBy: &userID,
			Status:      "succeeded",
			LogTail:     "l1\nl2\nl3\nl4\n",
		}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return false }

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+"/logs?tail_lines=2", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal logs status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var termResp struct {
		Data struct {
			Logs      string `json:"logs"`
			Source    string `json:"source"`
			Truncated bool   `json:"truncated"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &termResp); err != nil {
		t.Fatalf("unmarshal terminal logs: %v", err)
	}
	if termResp.Data.Source != "db_tail" || termResp.Data.Logs != "l3\nl4\n" || !termResp.Data.Truncated {
		t.Fatalf("unexpected terminal logs response: %+v", termResp.Data)
	}

	// Running job on online node calls compute.job_log_tail RPC.
	loadJobForLogFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{
			ID:          jobID,
			WorkspaceID: wsID,
			NodeID:      &nodeID,
			SubmittedBy: &userID,
			Status:      "running",
		}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }
	callNodeRPCFn = func(_ *Handler, _ context.Context, _ uuid.UUID, op string, _ any, _ time.Duration) (node.RPCResponse, error) {
		if op != "compute.job_log_tail" {
			t.Fatalf("unexpected RPC op: %s", op)
		}
		raw, _ := json.Marshal(map[string]any{"logs": "live line 1\nlive line 2\n", "truncated": false})
		return node.RPCResponse{OK: true, Payload: raw}, nil
	}
	reqLive := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+"/logs?max_bytes=999999", nil)
	reqLive = reqLive.WithContext(auth.ContextWithPrincipal(reqLive.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthPAT}))
	recLive := httptest.NewRecorder()
	router.ServeHTTP(recLive, reqLive)
	if recLive.Code != http.StatusOK {
		t.Fatalf("live logs status = %d, want 200 (body=%s)", recLive.Code, recLive.Body.String())
	}
	var liveResp struct {
		Data struct {
			Logs   string `json:"logs"`
			Source string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recLive.Body.Bytes(), &liveResp); err != nil {
		t.Fatalf("unmarshal live logs: %v", err)
	}
	if liveResp.Data.Source != "agent_rpc" || liveResp.Data.Logs != "live line 1\nlive line 2\n" {
		t.Fatalf("unexpected live logs response: %+v", liveResp.Data)
	}
}

func TestLogHubEnforcesMaxJobsMaxSubsAndDropsPostEOF(t *testing.T) {
	saveComputeTestHooks(t)

	hub := NewLogHub()
	hub.maxJobs = 2
	hub.maxSubsPerJob = 2
	hub.ringSize = 2
	hub.subBufSize = 2

	j1 := uuid.New()
	j2 := uuid.New()
	j3 := uuid.New()

	// Per-job subscriber cap enforcement.
	ch1a, unsub1a := hub.Subscribe(j1)
	defer unsub1a()
	_, unsub1b := hub.Subscribe(j1)
	defer unsub1b()

	ch1c, unsub1c := hub.Subscribe(j1)
	defer unsub1c()
	if _, open := <-ch1c; open {
		t.Fatal("expected 3rd subscriber on same job to receive closed channel")
	}

	// Global maxJobs enforcement when all streams have active subscribers.
	_, unsub2 := hub.Subscribe(j2)
	_, _, ch3, unsub3, ok3 := hub.SubscribeWithReplay(j3)
	if ok3 {
		unsub3()
		t.Fatal("expected SubscribeWithReplay to fail when maxJobs is reached")
	}
	if _, open := <-ch3; open {
		t.Fatal("expected rejected SubscribeWithReplay channel to be closed")
	}
	ch3Pub, unsub3Pub := hub.Subscribe(j3)
	unsub3Pub()
	if _, open := <-ch3Pub; open {
		t.Fatal("expected rejected Subscribe channel to be closed")
	}

	// StreamJobLogsSSE must return 503 LOG_STREAM_BUSY when LogHub is full.
	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }
	loadJobForLogFn = func(_ *Handler, _ context.Context, _, jID uuid.UUID) (JobDTO, error) {
		return JobDTO{ID: jID, WorkspaceID: wsID, NodeID: &nodeID, SubmittedBy: &userID, Status: "running"}, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "cap-secret"})
	h.WithLogSink(hub)
	router := newComputeLogArtifactTestRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+j3.String()+"/logs/stream", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("SSE when full status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "LOG_STREAM_BUSY") {
		t.Fatalf("expected LOG_STREAM_BUSY error code, got: %s", rec.Body.String())
	}

	// Freeing an idle stream allows a new job to subscribe.
	unsub2()
	_, _, _, unsub3After, ok3After := hub.SubscribeWithReplay(j3)
	if !ok3After {
		t.Fatal("expected SubscribeWithReplay to succeed after freeing idle stream")
	}
	unsub3After()

	// Late non-EOF chunks published after EOF must be dropped so EOF is never evicted.
	hub.Publish(j1, LogChunk{JobID: j1, Stream: "stdout", Data: "before-eof\n"})
	hub.Publish(j1, LogChunk{JobID: j1, Stream: "system", EOF: true})
	hub.Publish(j1, LogChunk{JobID: j1, Stream: "stdout", Data: "late-1\n"})
	hub.Publish(j1, LogChunk{JobID: j1, Stream: "stdout", Data: "late-2\n"})
	hub.Publish(j1, LogChunk{JobID: j1, Stream: "stdout", Data: "late-3\n"})

	var sawEOF, sawLate bool
	for {
		select {
		case chunk := <-ch1a:
			if chunk.EOF {
				sawEOF = true
			}
			if strings.Contains(chunk.Data, "late-") {
				sawLate = true
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	if !sawEOF {
		t.Fatal("expected EOF marker to remain in subscriber buffer")
	}
	if sawLate {
		t.Fatal("expected late non-EOF chunks after EOF to be dropped")
	}
	ring, _ := h.snapshotJobRing(j1)
	if len(ring) == 0 || !ring[len(ring)-1].EOF {
		t.Fatalf("expected EOF marker to remain at tail of ring buffer, got %+v", ring)
	}
}

func TestTruncateLogTailAndReadArtifactTextHonorMaxBytesWithInvalidUTF8(t *testing.T) {
	saveComputeTestHooks(t)

	// Interleaved invalid UTF-8 bytes expand 2 -> 4 bytes each under U+FFFD replacement
	// (consecutive invalid bytes collapse to a single U+FFFD in Go's strings.ToValidUTF8).
	invalid := strings.Repeat("a\xff", 32)
	sliced, truncated := sliceLogTail(invalid, 200, 64)
	if !utf8.ValidString(sliced) {
		t.Fatalf("sliceLogTail produced invalid UTF-8")
	}
	if len(sliced) > 64 {
		t.Fatalf("sliceLogTail len = %d, want <= 64", len(sliced))
	}
	if !truncated {
		t.Fatalf("expected sliceLogTail truncated=true when sanitized bytes exceed maxBytes")
	}

	tail := TruncateLogTail(invalid, 64)
	if !utf8.ValidString(tail) || len(tail) > 64 {
		t.Fatalf("TruncateLogTail len=%d valid=%v, want <= 64 and valid UTF-8", len(tail), utf8.ValidString(tail))
	}
	if tiny := TruncateLogTail("\xff", 2); !utf8.ValidString(tiny) || len(tiny) > 2 {
		t.Fatalf("TruncateLogTail tiny len=%d valid=%v, want <= 2 and valid UTF-8", len(tiny), utf8.ValidString(tiny))
	}

	wsID := uuid.New()
	nodeID := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, gotWS, gotUser uuid.UUID) (string, error) {
		if gotWS == wsID && gotUser == userID {
			return auth.RoleMember, nil
		}
		return "", httpx.NotFound("workspace not found")
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, gotWS, gotNode uuid.UUID) (WorkspaceBindingDTO, error) {
		if gotWS == wsID && gotNode == nodeID {
			return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
		}
		return WorkspaceBindingDTO{}, httpx.NotFound("compute node not found")
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, gotWS, gotNode, gotUser uuid.UUID) (bool, error) {
		return gotWS == wsID && gotNode == nodeID && gotUser == userID, nil
	}
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, gotWS, gotJob uuid.UUID) (JobDTO, error) {
		return JobDTO{ID: gotJob, WorkspaceID: gotWS, NodeID: &nodeID, SubmittedBy: &userID, Status: "succeeded"}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "test-secret"})
	router := newComputeLogArtifactTestRouter(h)

	// Send exactly limit bytes (100) with interleaved invalid UTF-8 bytes so U+FFFD expansion hits 200 bytes.
	const limit = int64(100)
	rawPayload := bytes.Repeat([]byte{'a', 0xff}, int(limit)/2)
	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		var p struct {
			Ticket string `json:"ticket"`
		}
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return err
		}
		go func() {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/agent/compute/transfers/"+p.Ticket, bytes.NewReader(rawPayload))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
		}()
		return nil
	}

	got, err := h.ReadArtifactText(context.Background(), wsID, jobID, userID, "out.log", limit)
	if err != nil {
		t.Fatalf("ReadArtifactText unexpected error (false 413?): %v", err)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("ReadArtifactText returned invalid UTF-8")
	}
	if int64(len(got)) > limit {
		t.Fatalf("ReadArtifactText len = %d, want <= %d", len(got), limit)
	}
}

func TestHandleArtifactErrorAbortsPushTicketImmediately(t *testing.T) {
	saveComputeTestHooks(t)

	wsID := uuid.New()
	nodeA := uuid.New()
	nodeB := uuid.New()
	jobID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeA, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) { return true, nil }
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) {
		return JobDTO{ID: jobID, WorkspaceID: wsID, NodeID: &nodeA, SubmittedBy: &userID, Status: "succeeded"}, nil
	}
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return true }

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "artifact-err-secret"})
	router := newComputeLogArtifactTestRouter(h)

	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		if env.Type != "compute.artifact_stream" {
			return nil
		}
		var streamReq struct {
			Ticket string `json:"ticket"`
			JobID  string `json:"job_id"`
		}
		if err := json.Unmarshal(env.Payload, &streamReq); err != nil {
			return err
		}
		if streamReq.Ticket == "" {
			t.Error("expected compute.artifact_stream payload to include ticket")
		}
		go func() {
			// Spoofed error from nodeB must NOT abort nodeA's ticket.
			spoofPayload, _ := json.Marshal(map[string]any{
				"ticket": streamReq.Ticket,
				"job_id": streamReq.JobID,
				"error":  "spoofed error",
			})
			h.HandleAgentMessage(context.Background(), nodeB, wsID, "compute.artifact_error", spoofPayload)
			if h.transfers.Len() != 1 {
				t.Errorf("spoofed compute.artifact_error aborted another node's ticket")
			}

			// Mismatched job_id from nodeA must NOT abort ticket.
			wrongJobPayload, _ := json.Marshal(map[string]any{
				"ticket": streamReq.Ticket,
				"job_id": uuid.New().String(),
				"error":  "wrong job",
			})
			h.HandleAgentMessage(context.Background(), nodeA, wsID, "compute.artifact_error", wrongJobPayload)
			if h.transfers.Len() != 1 {
				t.Errorf("mismatched job_id compute.artifact_error aborted ticket")
			}

			// Real error from owning nodeA aborts immediately.
			errPayload, _ := json.Marshal(map[string]any{
				"ticket": streamReq.Ticket,
				"job_id": streamReq.JobID,
				"error":  "outputs directory not found",
			})
			h.HandleAgentMessage(context.Background(), nodeA, wsID, "compute.artifact_error", errPayload)
		}()
		return nil
	}

	start := time.Now()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/compute/jobs/"+jobID.String()+"/artifacts/download?path=missing.log", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 TRANSFER_FAILED on compute.artifact_error, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "TRANSFER_FAILED") {
		t.Fatalf("expected TRANSFER_FAILED code, got: %s", rec.Body.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast-fail well under 2s, took %v", elapsed)
	}
	if h.transfers.Len() != 0 {
		t.Fatalf("expected transfer ticket cleaned up, got %d", h.transfers.Len())
	}
}
