package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
)

func TestAdminOverviewRequiresPrincipalViaRequireSystemOwner(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil)
	r := chi.NewRouter()
	r.With(auth.RequireSystemOwner(nil)).Get("/api/v1/admin/overview", h.Overview)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without principal, got %d", rec.Code)
	}
}

func TestDBFailoverRejectsInvalidTarget(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/db/failover", bytes.NewBufferString(`{"target":"tertiary"}`))
	rec := httptest.NewRecorder()
	h.DBFailover(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid target, got %d", rec.Code)
	}
}

func TestDownloadBackupRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	svc, err := backup.NewService(nil, backup.Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(nil, nil, svc, nil)

	r := chi.NewRouter()
	r.Get("/api/v1/admin/backups/{backupId}/download", h.DownloadBackup)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/backups/..%2Fsecret.tar.gz/download", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for traversal download attempt, got %d", rec.Code)
	}

	// Dot backupId must also be rejected.
	reqDot := httptest.NewRequest(http.MethodGet, "/api/v1/admin/backups/./download", nil)
	recDot := httptest.NewRecorder()
	r.ServeHTTP(recDot, reqDot)
	if recDot.Code == http.StatusOK {
		t.Fatalf("expected non-200 for dot backup download, got %d", recDot.Code)
	}

	// Valid backup download emits RFC-compliant Content-Disposition via mime.FormatMediaType.
	if err := os.WriteFile(filepath.Join(dir, "snap-1.tar.gz"), []byte("gz"), 0o640); err != nil {
		t.Fatal(err)
	}
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/admin/backups/snap-1.tar.gz/download", nil)
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid backup download, got %d", recOK.Code)
	}
	cd := recOK.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "filename=snap-1.tar.gz") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
}

func TestCreateBackupDecodesChunkedBodyAndRejectsInvalidChunkedJSON(t *testing.T) {
	dir := t.TempDir()
	svc, err := backup.NewService(nil, backup.Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(nil, nil, svc, nil)

	// Chunked transfer encoding sets ContentLength == -1; invalid JSON must be caught instead of ignored.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/backups", bytes.NewBufferString(`{"unknown_field":true}`))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	h.CreateBackup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid chunked JSON body, got %d", rec.Code)
	}

	// Valid chunked JSON body decodes cleanly.
	var parsed createBackupRequest
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/backups", bytes.NewBufferString(`{"note":"chunked note"}`))
	req2.ContentLength = -1
	if err := decodeOptionalJSON(req2, &parsed); err != nil {
		t.Fatalf("decodeOptionalJSON chunked: %v", err)
	}
	if parsed.Note != "chunked note" {
		t.Fatalf("parsed.Note = %q, want %q", parsed.Note, "chunked note")
	}
}

func TestVerifyBackupRejectsPATViaRequireSessionOnly(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil)
	r := chi.NewRouter()
	r.With(auth.RequireSessionOnly).Post("/api/v1/admin/backups/{backupId}/verify", h.VerifyBackup)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/backups/snap.tar.gz/verify", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthPAT,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SESSION_REQUIRED for PAT on VerifyBackup, got %d", rec.Code)
	}
}
