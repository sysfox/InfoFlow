package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type mockStorageService struct {
	storage.Service
	mode     string
	writeS3  bool
	settings storage.PublicSettings
	usage    map[string]int64
	saveErr  error
	savedIn  *storage.SettingsInput
	testRes  *storage.TestResult
	testErr  error
	testIn   *storage.SettingsInput
}

func (m *mockStorageService) Mode() string                            { return m.mode }
func (m *mockStorageService) IsWriteS3() bool                         { return m.writeS3 }
func (m *mockStorageService) CurrentSettings() storage.PublicSettings { return m.settings }
func (m *mockStorageService) UsageSummary(_ context.Context) (map[string]int64, error) {
	return m.usage, nil
}
func (m *mockStorageService) SaveSettings(_ context.Context, input storage.SettingsInput, _ *uuid.UUID) (*storage.PublicSettings, error) {
	m.savedIn = &input
	if m.saveErr != nil {
		return nil, m.saveErr
	}
	pub := m.settings
	return &pub, nil
}
func (m *mockStorageService) TestConnection(_ context.Context, candidate storage.SettingsInput) (*storage.TestResult, error) {
	m.testIn = &candidate
	return m.testRes, m.testErr
}

func TestAdminStorageGetAndUpdateSettings(t *testing.T) {
	svc := &mockStorageService{
		mode:    storage.BackendS3,
		writeS3: true,
		settings: storage.PublicSettings{
			Enabled:                   true,
			Provider:                  storage.ProviderCOS,
			Bucket:                    "my-bucket",
			Region:                    "ap-guangzhou",
			AccessKeyIDMasked:         "****1234",
			AccessKeyIDConfigured:     true,
			SecretAccessKeyMasked:     "****5678",
			SecretAccessKeyConfigured: true,
			CDNAuthMode:               storage.CDNAuthModeEdgeOneTypeA,
		},
		usage: map[string]int64{"attachments": 12, "compute_bundles": 3},
	}

	h := NewHandler(nil, nil, nil, nil).WithStorage(svc, nil, true)

	// GET returns exact response envelope.
	rec := httptest.NewRecorder()
	h.GetStorageSettings(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/storage/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var env struct {
		Data storageSettingsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.EffectiveMode != "s3" || !env.Data.SigningSecretPersistent {
		t.Fatalf("unexpected response metadata: %+v", env.Data)
	}
	if env.Data.Usage["attachments"] != 12 || env.Data.Settings.AccessKeyIDMasked != "****1234" {
		t.Fatalf("unexpected response body: %+v", env.Data)
	}

	// PATCH maps ErrS3ObjectsExist to 409 STORAGE_S3_OBJECTS_EXIST.
	svc.saveErr = storage.ErrS3ObjectsExist
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/storage/settings", bytes.NewBufferString(`{"bucket":"other-bucket"}`))
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
	recPatch := httptest.NewRecorder()
	h.UpdateStorageSettings(recPatch, req)
	if recPatch.Code != http.StatusConflict || !strings.Contains(recPatch.Body.String(), `"STORAGE_S3_OBJECTS_EXIST"`) {
		t.Fatalf("PATCH conflict = %d (%s), want 409 STORAGE_S3_OBJECTS_EXIST", recPatch.Code, recPatch.Body.String())
	}

	// PATCH rejects PAT via RequireSessionOnly.
	r := chi.NewRouter()
	r.With(auth.RequireSessionOnly).Patch("/api/v1/admin/storage/settings", h.UpdateStorageSettings)
	patReq := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/storage/settings", bytes.NewBufferString(`{"enabled":false}`))
	patReq = patReq.WithContext(auth.ContextWithPrincipal(patReq.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthPAT}))
	patRec := httptest.NewRecorder()
	r.ServeHTTP(patRec, patReq)
	if patRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for PAT on PATCH /storage/settings, got %d", patRec.Code)
	}
}

func TestAdminStorageTestConnectionAndMigrationGuard(t *testing.T) {
	svc := &mockStorageService{
		mode:    storage.BackendLocal,
		writeS3: false,
		testRes: &storage.TestResult{
			OK:              true,
			BucketReachable: true,
			PutHeadDeleteOK: true,
			LatencyMS:       42,
		},
	}
	h := NewHandler(nil, nil, nil, nil).WithStorage(svc, nil, false)

	// POST /test works even when body is empty.
	rec := httptest.NewRecorder()
	h.TestStorageConnection(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/storage/test", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"put_head_delete_ok":true`) {
		t.Fatalf("POST /test = %d (%s)", rec.Code, rec.Body.String())
	}

	// POST /migrate-local rejected when S3 write is disabled.
	migRec := httptest.NewRecorder()
	h.StartStorageMigration(migRec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/storage/migrate-local", bytes.NewBufferString(`{"dry_run":true}`)))
	if migRec.Code != http.StatusBadRequest || !strings.Contains(migRec.Body.String(), `"STORAGE_S3_DISABLED"`) {
		t.Fatalf("expected 400 STORAGE_S3_DISABLED, got %d (%s)", migRec.Code, migRec.Body.String())
	}

	// GET /migrate-local returns idle initially.
	statusRec := httptest.NewRecorder()
	h.GetStorageMigrationStatus(statusRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/storage/migrate-local", nil))
	if statusRec.Code != http.StatusOK || !strings.Contains(statusRec.Body.String(), `"status":"idle"`) {
		t.Fatalf("GET /migrate-local = %d (%s)", statusRec.Code, statusRec.Body.String())
	}
}

func TestMigrationRunnerStateTransitions(t *testing.T) {
	mr := newMigrationRunner()
	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})

	snap, ok := mr.tryStart(func(onProgress func(storage.MigrationReport)) (*storage.MigrationReport, error) {
		close(startedCh)
		onProgress(storage.MigrationReport{Total: 5, Migrated: 2, Errors: []string{}})
		<-releaseCh
		return &storage.MigrationReport{Total: 5, Migrated: 4, Failed: 1, Errors: []string{"err1"}}, errors.New("partial failure")
	})
	if !ok || !snap.Started || snap.Status != "running" {
		t.Fatalf("unexpected start snapshot: ok=%v snap=%+v", ok, snap)
	}
	<-startedCh

	if _, ok2 := mr.tryStart(func(_ func(storage.MigrationReport)) (*storage.MigrationReport, error) { return nil, nil }); ok2 {
		t.Fatal("expected concurrent tryStart to be rejected while running")
	}

	close(releaseCh)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := mr.snapshot()
		if cur.Status != "running" {
			if cur.Status != "failed" || cur.Migrated != 4 || cur.Failed != 1 || len(cur.Errors) < 2 {
				t.Fatalf("unexpected final status: %+v", cur)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for migration runner completion")
}
