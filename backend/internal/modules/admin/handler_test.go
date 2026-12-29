package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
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
}
