package compute

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

func testTransferRouter(reg *TransferRegistry) http.Handler {
	r := chi.NewRouter()
	r.HandleFunc("/api/v1/agent/compute/transfers/{ticket}", reg.ServeAgentTransfer)
	return r
}

func waitForGoroutines(t *testing.T, baseline int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("goroutine leak detected: baseline=%d current=%d", baseline, runtime.NumGoroutine())
}

func TestUploadBundleOfflineReturns503(t *testing.T) {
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

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{
			ID:             uuid.New(),
			NodeID:         nodeID,
			WorkspaceID:    wsID,
			Enabled:        true,
			StorageQuotaGB: 10,
		}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{SigningSecret: "test-secret", MaxBundleMB: 10})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/bundles", h.UploadBundle)

	// 1. Multipart upload to offline node -> 503 NODE_OFFLINE.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "code.zip")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte("PK\x03\x04dummy"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/bundles", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 Service Unavailable, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "NODE_OFFLINE") {
		t.Fatalf("expected NODE_OFFLINE code, got: %s", rec.Body.String())
	}

	// 2. Direct StreamBundleFromReader call on offline node -> 503 NODE_OFFLINE.
	_, err = h.StreamBundleFromReader(context.Background(), wsID, nodeID, userID, "code.zip", 10, bytes.NewReader([]byte("0123456789")))
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || apiErr.Code != "NODE_OFFLINE" {
		t.Fatalf("expected *httpx.APIError 503 NODE_OFFLINE, got %v", err)
	}

	// 3. Unauthorized member does not get node online/offline oracle (403 first).
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	reqUnauth := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/bundles", bytes.NewReader([]byte("abc")))
	reqUnauth.Header.Set("Content-Type", "application/octet-stream")
	reqUnauth = reqUnauth.WithContext(auth.ContextWithPrincipal(reqUnauth.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	recUnauth := httptest.NewRecorder()
	r.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized member on offline node, got %d: %s", recUnauth.Code, recUnauth.Body.String())
	}
}

func TestTransferRegistryPullAndAbortCleansUp(t *testing.T) {
	reg := NewTransferRegistry("hmac-test-secret", 4)
	srv := httptest.NewServer(testTransferRouter(reg))
	defer srv.Close()

	client := srv.Client()
	nodeID := uuid.New()
	wsID := uuid.New()

	// 1. Forged / invalid HMAC ticket returns 403.
	resp, err := client.Get(srv.URL + "/api/v1/agent/compute/transfers/forged.12345.pull.deadbeef")
	if err != nil {
		t.Fatalf("invalid ticket request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid HMAC ticket, got %d", resp.StatusCode)
	}

	// 2. Valid pull ticket streams payload once; replay returns 404; wrong method returns 405.
	payload := []byte("hello-zero-disk-bundle-payload")
	pr, pw := io.Pipe()
	ticket, _, err := reg.CreatePullTicket(TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		Filename:    "exp.zip",
	}, pr)
	if err != nil {
		t.Fatalf("CreatePullTicket: %v", err)
	}
	if reg.Len() != 1 {
		t.Fatalf("expected 1 active entry, got %d", reg.Len())
	}

	// Tampering with signature returns 403 without consuming the real ticket.
	tampered := ticket[:len(ticket)-2] + "ff"
	if strings.HasSuffix(ticket, "ff") {
		tampered = ticket[:len(ticket)-2] + "00"
	}
	resp, err = client.Get(srv.URL + "/api/v1/agent/compute/transfers/" + tampered)
	if err != nil {
		t.Fatalf("tampered ticket request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for tampered ticket, got %d", resp.StatusCode)
	}

	// Wrong HTTP method (PUT on pull ticket) returns 405.
	putReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/agent/compute/transfers/"+ticket, strings.NewReader("nope"))
	resp, err = client.Do(putReq)
	if err != nil {
		t.Fatalf("wrong method request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for PUT on pull ticket, got %d", resp.StatusCode)
	}

	// Consume valid ticket.
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		_, _ = pw.Write(payload)
		_ = pw.Close()
	}()

	resp, err = client.Get(srv.URL + "/api/v1/agent/compute/transfers/" + ticket)
	if err != nil {
		t.Fatalf("valid pull request: %v", err)
	}
	got, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	writerWG.Wait()
	if readErr != nil {
		t.Fatalf("read pull body: %v", readErr)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("unexpected pull response: status=%d got=%q want=%q", resp.StatusCode, string(got), string(payload))
	}
	if reg.Len() != 0 {
		t.Fatalf("expected entry removed after single use, got %d", reg.Len())
	}

	// Replay same ticket -> 404.
	resp, err = client.Get(srv.URL + "/api/v1/agent/compute/transfers/" + ticket)
	if err != nil {
		t.Fatalf("replay ticket request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on ticket replay, got %d", resp.StatusCode)
	}

	// 3. Expired ticket returns 403 and CleanupExpired closes pipe and deletes entry.
	now := time.Now().UTC()
	reg.nowFn = func() time.Time { return now }
	reg.ttl = 50 * time.Millisecond
	expPR, expPW := io.Pipe()
	expTicket, _, err := reg.CreatePullTicket(TransferMeta{NodeID: nodeID, WorkspaceID: wsID}, expPR)
	if err != nil {
		t.Fatalf("CreatePullTicket (expiry): %v", err)
	}
	now = now.Add(time.Second)
	resp, err = client.Get(srv.URL + "/api/v1/agent/compute/transfers/" + expTicket)
	if err != nil {
		t.Fatalf("expired ticket request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for expired ticket, got %d", resp.StatusCode)
	}
	if reg.Len() != 0 {
		t.Fatalf("expected expired ticket purged, got %d", reg.Len())
	}
	if _, wErr := expPW.Write([]byte("late")); wErr == nil {
		t.Fatal("expected pipe write to fail after ticket expiry cleanup")
	}
	_ = expPW.Close()

	// CleanupExpired sweep test.
	now = time.Now().UTC()
	swPR, swPW := io.Pipe()
	if _, _, err := reg.CreatePullTicket(TransferMeta{NodeID: nodeID, WorkspaceID: wsID}, swPR); err != nil {
		t.Fatalf("CreatePullTicket (sweep): %v", err)
	}
	now = now.Add(2 * time.Second)
	reg.CleanupExpired()
	if reg.Len() != 0 {
		t.Fatalf("expected CleanupExpired to clear entry, got %d", reg.Len())
	}
	if _, wErr := swPW.Write([]byte("late")); wErr == nil {
		t.Fatal("expected pipe write to fail after CleanupExpired")
	}
	_ = swPW.Close()

	// 4. Mid-stream client context cancel closes pipe, cleans registry, and leaks zero goroutines.
	reg.nowFn = time.Now
	reg.ttl = 60 * time.Second
	baseline := runtime.NumGoroutine()

	cancelPR, cancelPW := io.Pipe()
	cancelTicket, _, err := reg.CreatePullTicket(TransferMeta{NodeID: nodeID, WorkspaceID: wsID}, cancelPR)
	if err != nil {
		t.Fatalf("CreatePullTicket (cancel): %v", err)
	}

	writerErrCh := make(chan error, 1)
	go func() {
		chunk := make([]byte, 32*1024)
		for {
			if _, wErr := cancelPW.Write(chunk); wErr != nil {
				writerErrCh <- wErr
				_ = cancelPW.Close()
				return
			}
		}
	}()

	reqCtx, cancelReq := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/api/v1/agent/compute/transfers/"+cancelTicket, nil)
	cancelResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("start cancel pull: %v", err)
	}
	buf := make([]byte, 1024)
	if _, rErr := io.ReadFull(cancelResp.Body, buf); rErr != nil {
		t.Fatalf("read initial chunk: %v", rErr)
	}
	cancelReq()
	_ = cancelResp.Body.Close()

	select {
	case wErr := <-writerErrCh:
		if wErr == nil {
			t.Fatal("expected writer error after client cancel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pipe writer to unblock after client cancel")
	}
	if reg.Len() != 0 {
		t.Fatalf("expected 0 entries after cancel, got %d", reg.Len())
	}
	waitForGoroutines(t, baseline+1, 3*time.Second)

	// 5. Capacity enforcement (maxEntries=4).
	var closers []io.Closer
	for i := 0; i < 4; i++ {
		prI, pwI := io.Pipe()
		closers = append(closers, pwI)
		if _, _, err := reg.CreatePullTicket(TransferMeta{NodeID: nodeID, WorkspaceID: wsID}, prI); err != nil {
			t.Fatalf("entry %d failed unexpectedly: %v", i, err)
		}
	}
	extraPR, extraPW := io.Pipe()
	defer extraPW.Close()
	defer extraPR.Close()
	if _, _, err := reg.CreatePullTicket(TransferMeta{NodeID: nodeID, WorkspaceID: wsID}, extraPR); err == nil {
		t.Fatal("expected capacity error when exceeding maxEntries")
	}
	for _, c := range closers {
		_ = c.Close()
	}
	reg.AbortAll()
	if reg.Len() != 0 {
		t.Fatalf("expected 0 entries after AbortAll, got %d", reg.Len())
	}
}

func TestTransferRegistryPushStreamsDirectly(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	reg := NewTransferRegistry("hmac-push-secret", 8)
	srv := httptest.NewServer(testTransferRouter(reg))
	defer srv.Close()

	pr, pw := io.Pipe()
	defer pr.Close()

	ticket, _, err := reg.CreatePushTicket(TransferMeta{
		NodeID:      uuid.New(),
		WorkspaceID: uuid.New(),
		JobID:       ptrUUID(uuid.New()),
		RelPath:     "results/model.bin",
		MaxBytes:    2 << 20,
	}, pw)
	if err != nil {
		t.Fatalf("CreatePushTicket: %v", err)
	}

	firstChunk := bytes.Repeat([]byte("A"), 16*1024)
	secondChunk := make([]byte, 64*1024)
	_, _ = rand.Read(secondChunk)

	// Prove direct streaming: reader receives chunk 1 BEFORE chunk 2 is even written by the PUT body!
	clientPR, clientPW := io.Pipe()
	putDone := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/agent/compute/transfers/"+ticket, clientPR)
		resp, doErr := srv.Client().Do(req)
		if doErr != nil {
			putDone <- -1
			return
		}
		_ = resp.Body.Close()
		putDone <- resp.StatusCode
	}()

	if _, err := clientPW.Write(firstChunk); err != nil {
		t.Fatalf("write chunk 1: %v", err)
	}

	got1 := make([]byte, len(firstChunk))
	read1Done := make(chan error, 1)
	go func() {
		_, rErr := io.ReadFull(pr, got1)
		read1Done <- rErr
	}()
	select {
	case rErr := <-read1Done:
		if rErr != nil {
			t.Fatalf("read chunk 1 before chunk 2: %v", rErr)
		}
		if !bytes.Equal(got1, firstChunk) {
			t.Fatal("chunk 1 payload mismatch")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("PUT body did not stream chunk 1 directly to io.Pipe reader before EOF")
	}

	if _, err := clientPW.Write(secondChunk); err != nil {
		t.Fatalf("write chunk 2: %v", err)
	}
	_ = clientPW.Close()

	got2, err := io.ReadAll(pr)
	if err != nil {
		t.Fatalf("read chunk 2: %v", err)
	}
	if !bytes.Equal(got2, secondChunk) {
		t.Fatal("chunk 2 payload mismatch")
	}

	select {
	case code := <-putDone:
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK from PUT push, got %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for PUT response")
	}

	// Confirm zero temp files created in TMPDIR.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("readdir tmpDir: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, filepath.Join(tmpDir, e.Name()))
		}
		t.Fatalf("expected zero temp files during streaming push, found: %v", names)
	}

	if reg.Len() != 0 {
		t.Fatalf("expected 0 entries after push completes, got %d", reg.Len())
	}

	// Verify MaxBytes rejects oversized push with 413.
	ovPR, ovPW := io.Pipe()
	ovTicket, _, err := reg.CreatePushTicket(TransferMeta{
		NodeID:      uuid.New(),
		WorkspaceID: uuid.New(),
		MaxBytes:    16,
	}, ovPW)
	if err != nil {
		t.Fatalf("CreatePushTicket (oversized): %v", err)
	}
	drainErr := make(chan error, 1)
	go func() {
		_, rErr := io.Copy(io.Discard, ovPR)
		drainErr <- rErr
	}()
	ovReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/agent/compute/transfers/"+ovTicket, bytes.NewReader(bytes.Repeat([]byte("X"), 32)))
	ovResp, err := srv.Client().Do(ovReq)
	if err != nil {
		t.Fatalf("oversized PUT: %v", err)
	}
	_ = ovResp.Body.Close()
	if ovResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized push, got %d", ovResp.StatusCode)
	}
	if rErr := <-drainErr; rErr == nil {
		t.Fatal("expected reader error when push exceeded MaxBytes")
	}
}

func ptrUUID(u uuid.UUID) *uuid.UUID {
	return &u
}

func TestResolveBundleStreamLimitReturnsQuotaExceeded(t *testing.T) {
	// sizeHint > maxBundleBytes -> 413 QUOTA_EXCEEDED
	_, _, err := resolveBundleStreamLimit(200, 100, 500)
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "QUOTA_EXCEEDED" {
		t.Fatalf("expected 413 QUOTA_EXCEEDED when sizeHint > maxBundleBytes, got %v", err)
	}

	// remainingQuota <= 0 -> 413 QUOTA_EXCEEDED
	_, _, err = resolveBundleStreamLimit(10, 100, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "QUOTA_EXCEEDED" {
		t.Fatalf("expected 413 QUOTA_EXCEEDED when remainingQuota <= 0, got %v", err)
	}

	// sizeHint > remainingQuota -> 413 QUOTA_EXCEEDED
	_, _, err = resolveBundleStreamLimit(80, 100, 50)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "QUOTA_EXCEEDED" {
		t.Fatalf("expected 413 QUOTA_EXCEEDED when sizeHint > remainingQuota, got %v", err)
	}

	// Streaming cap chooses min(maxBundleBytes, remainingQuota).
	limit, _, err := resolveBundleStreamLimit(0, 100, 60)
	if err != nil || limit != 60 {
		t.Fatalf("expected streamLimit=60 err=nil, got limit=%d err=%v", limit, err)
	}
	limit, _, err = resolveBundleStreamLimit(0, 100, 200)
	if err != nil || limit != 100 {
		t.Fatalf("expected streamLimit=100 err=nil, got limit=%d err=%v", limit, err)
	}

	// Retention days clamp guards against time.Duration overflow.
	if got := clampRetentionDays(0); got != defaultRetentionDays {
		t.Fatalf("expected default retention days, got %d", got)
	}
	if got := clampRetentionDays(-5); got != defaultRetentionDays {
		t.Fatalf("expected default retention days for negative input, got %d", got)
	}
	if got := clampRetentionDays(1_000_000); got != maxRetentionDays {
		t.Fatalf("expected retention days clamped to %d, got %d", maxRetentionDays, got)
	}
	if got := clampRetentionDays(14); got != 14 {
		t.Fatalf("expected retention days 14, got %d", got)
	}
}

func TestTransferRegistryAbortReturnsBoolAndPropagatesError(t *testing.T) {
	reg := NewTransferRegistry("hmac-abort-secret", 4)
	pr, pw := io.Pipe()
	defer pr.Close()

	ticket, _, err := reg.CreatePushTicket(TransferMeta{
		NodeID:      uuid.New(),
		WorkspaceID: uuid.New(),
	}, pw)
	if err != nil {
		t.Fatalf("CreatePushTicket: %v", err)
	}

	customErr := errors.New("agent reported missing artifact")
	readErrCh := make(chan error, 1)
	go func() {
		_, rErr := pr.Read(make([]byte, 16))
		readErrCh <- rErr
	}()

	if !reg.Abort(ticket, customErr) {
		t.Fatal("expected Abort to return true for live ticket")
	}
	if reg.Abort(ticket, customErr) {
		t.Fatal("expected second Abort to return false after removal")
	}
	if reg.Len() != 0 {
		t.Fatalf("expected 0 entries after Abort, got %d", reg.Len())
	}

	select {
	case rErr := <-readErrCh:
		if !errors.Is(rErr, customErr) {
			t.Fatalf("expected pipe reader error %v, got %v", customErr, rErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pipe reader to fail on Abort")
	}
}
