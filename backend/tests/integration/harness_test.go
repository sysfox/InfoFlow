//go:build integration

package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/router"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultTestDatabaseURL = "postgres://infoflow_test:infoflow_test_pw@127.0.0.1:15432/infoflow_test?sslmode=disable"
	defaultTestRedisURL    = "redis://:infoflow_test_redis_pw@127.0.0.1:16379/0"
	testSigningSecret      = "test-signing-secret-0123456789abcdef0123456789abcdef"
)

type envOptions struct {
	allowRegistration bool
	cookieSecure      bool
	corsOrigins       []string
	rateLimitPerMin   int64
}

type envOption func(*envOptions)

func withAllowRegistration(v bool) envOption {
	return func(o *envOptions) { o.allowRegistration = v }
}

func withCookieSecure(v bool) envOption {
	return func(o *envOptions) { o.cookieSecure = v }
}

func withCORSOrigins(origins ...string) envOption {
	return func(o *envOptions) { o.corsOrigins = origins }
}

type testEnv struct {
	t           *testing.T
	baseURL     string
	pool        *pgxpool.Pool
	dbMgr       *db.Manager
	rdb         *redisx.Client
	store       storage.ObjectStore
	sessions    *auth.SessionStore
	broker      *realtime.Broker
	nodeH       *node.Handler
	server      *httptest.Server
	uploadDir   string
	backupDir   string
	reportDir   string
	releasesDir string
}

func testDatabaseURL() string {
	if v := strings.TrimSpace(os.Getenv("INFOFLOW_TEST_DATABASE_URL")); v != "" {
		return v
	}
	return defaultTestDatabaseURL
}

func testRedisURL() string {
	if v := strings.TrimSpace(os.Getenv("INFOFLOW_TEST_REDIS_URL")); v != "" {
		return v
	}
	return defaultTestRedisURL
}

func newTestEnv(t *testing.T, opts ...envOption) *testEnv {
	t.Helper()

	o := envOptions{
		allowRegistration: false,
		cookieSecure:      false,
		corsOrigins:       []string{"http://127.0.0.1:13000", "http://localhost:13000"},
		rateLimitPerMin:   10000,
	}
	for _, fn := range opts {
		fn(&o)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := db.Connect(ctx, testDatabaseURL())
	if err != nil {
		t.Fatalf("db.Connect(%s): %v", testDatabaseURL(), err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redisx.Connect(ctx, testRedisURL())
	if err != nil {
		t.Fatalf("redisx.Connect(%s): %v", testRedisURL(), err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	// Cleanly reset Postgres schema and Redis DB before every test.
	if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public;"); err != nil {
		t.Fatalf("reset postgres schema: %v", err)
	}
	if err := rdb.RDB.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flush test redis db: %v", err)
	}
	if _, err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}

	dbMgr := db.WrapSinglePool(pool)

	uploadDir := t.TempDir()
	backupDir := t.TempDir()
	reportDir := t.TempDir()
	releasesDir := t.TempDir()

	cfg := &config.Config{
		CORSOrigins:          o.corsOrigins,
		AllowRegistration:    o.allowRegistration,
		CookieSecure:         o.cookieSecure,
		SigningSecret:        testSigningSecret,
		SessionTTL:           24 * time.Hour,
		UploadDir:            uploadDir,
		MaxUploadMB:          10,
		BackupDir:            backupDir,
		BackupEnabled:        true,
		BackupIncludeUploads: true,
		BackupRetentionCount: 14,
		BackupRetentionDays:  30,
		ReportDir:            reportDir,
		ReportEnabled:        false,
		ServeUI:              false,
		RateLimitPerMin:      o.rateLimitPerMin,
		ReadyRequireRedis:    true,
		AgentReleasesDir:     releasesDir,
		AgentMaxBinaryMB:     32,
	}

	store, err := storage.NewLocalDiskStore(uploadDir)
	if err != nil {
		t.Fatalf("storage.NewLocalDiskStore: %v", err)
	}

	backupSvc, err := backup.NewService(dbMgr, backup.Options{
		BackupDir:      backupDir,
		UploadDir:      uploadDir,
		Enabled:        true,
		RetentionCount: 14,
		RetentionDays:  30,
		IncludeUploads: true,
	})
	if err != nil {
		t.Fatalf("backup.NewService: %v", err)
	}

	sessions := auth.NewSessionStore(dbMgr, rdb, cfg.SessionTTL)
	broker := realtime.NewBroker(rdb, dbMgr)
	logStats := telemetry.NewLogStats()
	httpCollector := telemetry.NewHTTPCollector(500 * time.Millisecond)
	reporter := telemetry.NewReporter(telemetry.ReportOptions{
		Enabled:   false,
		ReportDir: reportDir,
	}, logStats, httpCollector, dbMgr, rdb, backupSvc, broker.ActiveConnections)

	nodeH := node.NewHandler(dbMgr, rdb, broker, node.Options{
		ReleasesDir:    releasesDir,
		MaxBinaryMB:    cfg.AgentMaxBinaryMB,
		SigningSecret:  cfg.SigningSecret,
		AllowedOrigins: cfg.CORSOrigins,
		RequireHTTPS:   cfg.CookieSecure,
	})

	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	brokerDone := make(chan struct{})
	go func() {
		defer close(brokerDone)
		broker.Start(workerCtx)
	}()
	t.Cleanup(func() {
		cancelWorkers()
		<-brokerDone
	})

	handler := router.NewWithRuntime(cfg, dbMgr, rdb, store, router.RuntimeDeps{
		Sessions:      sessions,
		Broker:        broker,
		Backup:        backupSvc,
		HTTPCollector: httpCollector,
		Reporter:      reporter,
		Nodes:         nodeH,
	})

	srv := httptest.NewServer(handler)
	// Registered last so LIFO cleanup closes HTTP/WS/SSE server BEFORE workers/Redis/Postgres close.
	t.Cleanup(srv.Close)

	return &testEnv{
		t:           t,
		baseURL:     srv.URL,
		pool:        pool,
		dbMgr:       dbMgr,
		rdb:         rdb,
		store:       store,
		sessions:    sessions,
		broker:      broker,
		nodeH:       nodeH,
		server:      srv,
		uploadDir:   uploadDir,
		backupDir:   backupDir,
		reportDir:   reportDir,
		releasesDir: releasesDir,
	}
}

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type apiEnvelope struct {
	Data    json.RawMessage `json:"data"`
	Meta    json.RawMessage `json:"meta"`
	Summary json.RawMessage `json:"summary"`
	Error   *apiErrorBody   `json:"error"`
}

type testClient struct {
	env      *testEnv
	http     *http.Client
	jar      *cookiejar.Jar
	bearer   string
	sendCSRF bool
}

func (e *testEnv) newClient() *testClient {
	jar, err := cookiejar.New(nil)
	if err != nil {
		e.t.Fatalf("cookiejar.New: %v", err)
	}
	return &testClient{
		env:      e,
		jar:      jar,
		http:     &http.Client{Jar: jar, Timeout: 15 * time.Second},
		sendCSRF: true,
	}
}

func (e *testEnv) newPATClient(pat string) *testClient {
	return &testClient{
		env:      e,
		http:     &http.Client{Timeout: 15 * time.Second},
		bearer:   pat,
		sendCSRF: false,
	}
}

func (c *testClient) sessionCookie() *http.Cookie {
	if c.jar == nil {
		return nil
	}
	u, err := url.Parse(c.env.baseURL)
	if err != nil {
		return nil
	}
	for _, ck := range c.jar.Cookies(u) {
		if ck.Name == auth.CookieName && ck.Value != "" {
			return ck
		}
	}
	return nil
}

func (c *testClient) do(t *testing.T, method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	hasJSON := false
	if body != nil {
		switch v := body.(type) {
		case []byte:
			reader = bytes.NewReader(v)
		case string:
			reader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(raw)
			hasJSON = true
		}
	}

	req, err := http.NewRequest(method, c.env.baseURL+path, reader)
	if err != nil {
		t.Fatalf("http.NewRequest(%s %s): %v", method, path, err)
	}
	if hasJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	if c.sendCSRF && (method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete) {
		req.Header.Set("X-Requested-With", "InfoFlow")
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body %s %s: %v", method, path, err)
	}
	return resp, raw
}

func (c *testClient) doJSON(t *testing.T, method, path string, body any, outData any, headers ...map[string]string) (int, apiEnvelope) {
	t.Helper()
	var hdr map[string]string
	if len(headers) > 0 {
		hdr = headers[0]
	}
	resp, raw := c.do(t, method, path, body, hdr)
	var env apiEnvelope
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal JSON from %s %s (status=%d, body=%q): %v", method, path, resp.StatusCode, string(raw), err)
		}
	}
	if outData != nil && len(env.Data) > 0 && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.Unmarshal(env.Data, outData); err != nil {
			t.Fatalf("unmarshal data from %s %s (data=%s): %v", method, path, string(env.Data), err)
		}
	}
	return resp.StatusCode, env
}

func (c *testClient) mustJSON(t *testing.T, wantStatus int, method, path string, body any, outData any) apiEnvelope {
	t.Helper()
	status, env := c.doJSON(t, method, path, body, outData)
	if status != wantStatus {
		t.Fatalf("%s %s status = %d, want %d (error=%+v, data=%s)", method, path, status, wantStatus, env.Error, string(env.Data))
	}
	return env
}

func (c *testClient) expectError(t *testing.T, wantStatus int, wantCode string, method, path string, body any, headers ...map[string]string) {
	t.Helper()
	status, env := c.doJSON(t, method, path, body, nil, headers...)
	if status != wantStatus {
		t.Fatalf("%s %s status = %d, want %d (error=%+v)", method, path, status, wantStatus, env.Error)
	}
	if wantCode != "" {
		if env.Error == nil || env.Error.Code != wantCode {
			t.Fatalf("%s %s error = %+v, want code %q", method, path, env.Error, wantCode)
		}
	}
}

func (c *testClient) doMultipart(
	t *testing.T,
	method, path string,
	fields map[string]string,
	fileField, filename, contentType string,
	fileContent []byte,
) (int, apiEnvelope) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("WriteField %s: %v", k, err)
		}
	}
	if fileField != "" {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fileField, filename))
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		part, err := mw.CreatePart(h)
		if err != nil {
			t.Fatalf("CreatePart: %v", err)
		}
		if _, err := part.Write(fileContent); err != nil {
			t.Fatalf("write multipart file: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	resp, raw := c.do(t, method, path, buf.Bytes(), map[string]string{
		"Content-Type": mw.FormDataContentType(),
	})
	var env apiEnvelope
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &env)
	}
	return resp.StatusCode, env
}

type setupFixture struct {
	Client           *testClient
	UserID           uuid.UUID
	Email            string
	WorkspaceID      uuid.UUID
	WorkspaceSlug    string
	DefaultProjectID uuid.UUID
}

func (e *testEnv) setupOwner(t *testing.T, email, name, password, wsName string) setupFixture {
	t.Helper()
	client := e.newClient()
	var res struct {
		User struct {
			ID            uuid.UUID `json:"id"`
			Email         string    `json:"email"`
			IsSystemAdmin bool      `json:"is_system_admin"`
		} `json:"user"`
		Workspace struct {
			ID   uuid.UUID `json:"id"`
			Slug string    `json:"slug"`
		} `json:"workspace"`
	}
	client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"email":          email,
		"name":           name,
		"password":       password,
		"workspace_name": wsName,
	}, &res)
	if !res.User.IsSystemAdmin {
		t.Fatal("expected setup owner to have is_system_admin=true")
	}

	var projects []struct {
		ID         uuid.UUID `json:"id"`
		Identifier string    `json:"identifier"`
	}
	client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/workspaces/"+res.Workspace.ID.String()+"/projects", nil, &projects)
	if len(projects) == 0 {
		t.Fatal("expected setup to seed default project")
	}

	return setupFixture{
		Client:           client,
		UserID:           res.User.ID,
		Email:            res.User.Email,
		WorkspaceID:      res.Workspace.ID,
		WorkspaceSlug:    res.Workspace.Slug,
		DefaultProjectID: projects[0].ID,
	}
}

func (e *testEnv) inviteNewUser(
	t *testing.T,
	inviter *testClient,
	wsID uuid.UUID,
	email, name, password, role string,
	projectIDs []uuid.UUID,
) (*testClient, uuid.UUID) {
	t.Helper()
	body := map[string]any{
		"email": email,
		"role":  role,
	}
	if len(projectIDs) > 0 {
		body["project_ids"] = projectIDs
	}
	var created struct {
		Token string `json:"token"`
	}
	inviter.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/workspaces/"+wsID.String()+"/invites", body, &created)
	if created.Token == "" {
		t.Fatal("expected invite token")
	}

	guestClient := e.newClient()
	var preview struct {
		Role          string `json:"role"`
		EmailRequired bool   `json:"email_required"`
	}
	guestClient.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/invites/"+created.Token, nil, &preview)
	if preview.Role != role || !preview.EmailRequired {
		t.Fatalf("unexpected invite preview: %+v", preview)
	}

	var accepted struct {
		Role string `json:"role"`
		User struct {
			ID uuid.UUID `json:"id"`
		} `json:"user"`
	}
	guestClient.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/invites/"+created.Token+"/accept", map[string]any{
		"name":     name,
		"email":    email,
		"password": password,
	}, &accepted)
	if accepted.Role != role {
		t.Fatalf("accepted role = %q, want %q", accepted.Role, role)
	}
	return guestClient, accepted.User.ID
}

func (e *testEnv) wsURL(path string) string {
	return "ws" + strings.TrimPrefix(e.baseURL, "http") + path
}

func (e *testEnv) dialWS(path string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	return dialer.Dial(e.wsURL(path), headers)
}

type sseEvent struct {
	ID   string
	Name string
	Data string
}

type sseStream struct {
	cancel context.CancelFunc
	events chan sseEvent
	closed chan struct{}
	err    error
}

func (e *testEnv) openSSE(t *testing.T, client *testClient, path string) *sseStream {
	t.Helper()
	beforeActive := e.broker.ActiveConnections()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.baseURL+path, nil)
	if err != nil {
		cancel()
		t.Fatalf("new SSE request: %v", err)
	}
	if client.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+client.bearer)
	}
	// Use dedicated transport with no client timeout for streaming SSE.
	streamClient := &http.Client{Jar: client.jar}
	resp, err := streamClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("connect SSE %s: %v", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("SSE %s status = %d, want 200 (body=%s)", path, resp.StatusCode, string(raw))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("SSE Content-Type = %q, want text/event-stream", ct)
	}

	stream := &sseStream{
		cancel: cancel,
		events: make(chan sseEvent, 128),
		closed: make(chan struct{}),
	}

	go func() {
		defer close(stream.closed)
		defer close(stream.events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		var cur sseEvent
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if cur.Name != "" || cur.Data != "" {
					select {
					case stream.events <- cur:
					case <-ctx.Done():
						return
					}
				}
				cur = sseEvent{}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "id:") {
				cur.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			} else if strings.HasPrefix(line, "event:") {
				cur.Name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				cur.Data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
			stream.err = err
		}
	}()

	t.Cleanup(stream.Close)

	// Consume the mandatory initial resync event and wait until Broker.subscribe has registered.
	initial := stream.NextEvent(t, 5*time.Second)
	if initial.Name != "resync" {
		t.Fatalf("first SSE event = %q, want resync", initial.Name)
	}
	deadline := time.Now().Add(3 * time.Second)
	for e.broker.ActiveConnections() <= beforeActive && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return stream
}

func (s *sseStream) NextEvent(t *testing.T, timeout time.Duration) sseEvent {
	t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			t.Fatalf("SSE stream closed unexpectedly before receiving event (err=%v)", s.err)
		}
		return ev
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for SSE event", timeout)
		return sseEvent{}
	}
}

func (s *sseStream) WaitClosed(t *testing.T, timeout time.Duration) {
	t.Helper()
	select {
	case <-s.closed:
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for SSE stream to close", timeout)
	}
}

func (s *sseStream) Close() {
	s.cancel()
	<-s.closed
}
