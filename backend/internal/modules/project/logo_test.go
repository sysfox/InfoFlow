package project

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type stubLogoStorage struct {
	storage.Service
	providers []storage.UsageProvider
	putCalled bool
	putKey    string
	delCalled bool
	writeS3   bool
	modEnable bool
	modErr    error
}

func (s *stubLogoStorage) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}
func (s *stubLogoStorage) ModerationEnabled() bool { return s.modEnable }
func (s *stubLogoStorage) BuildKey(spec storage.KeySpec) (string, error) {
	return storage.BuildKey("", spec)
}
func (s *stubLogoStorage) PutObject(_ context.Context, key string, r io.Reader, opts storage.PutOptions) (storage.ObjectRef, int64, error) {
	n, err := io.Copy(io.Discard, io.LimitReader(r, opts.MaxBytes+1))
	if err != nil {
		return storage.ObjectRef{}, 0, err
	}
	if opts.MaxBytes > 0 && n > opts.MaxBytes {
		return storage.ObjectRef{}, 0, &storage.StatusError{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "FILE_TOO_LARGE",
			Message: "file exceeds maximum allowed size",
		}
	}
	s.putCalled = true
	s.putKey = key
	backend, bucket := storage.BackendLocal, ""
	if s.writeS3 {
		backend, bucket = storage.BackendS3, "bkt"
	}
	return storage.ObjectRef{Backend: backend, Bucket: bucket, Key: key}, n, nil
}
func (s *stubLogoStorage) ModerateImage(_ context.Context, _ storage.ObjectRef) (storage.ModerationResult, error) {
	if s.modErr != nil {
		return storage.ModerationResult{Allowed: false}, s.modErr
	}
	return storage.ModerationResult{Allowed: true}, nil
}
func (s *stubLogoStorage) DeleteObject(_ context.Context, _ storage.ObjectRef) error {
	s.delCalled = true
	return nil
}

func makeTestProjectLogoPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{R: 20, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWithStorageServiceRegistersProjectLogosUsageProvider(t *testing.T) {
	svc := &stubLogoStorage{}
	_ = NewHandler(nil, nil, nil).WithStorageService(svc)
	if len(svc.providers) != 1 || svc.providers[0].Name() != "project_logos" {
		t.Fatalf("expected project_logos UsageProvider, got %+v", svc.providers)
	}
	n, err := svc.providers[0].CountS3Objects(context.Background(), "bkt")
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) with nil db, got (%d, %v)", n, err)
	}
}

func TestStoreProjectLogoUploadKeyAndModeration(t *testing.T) {
	svc := &stubLogoStorage{writeS3: true, modEnable: true, modErr: storage.ErrModerationRejected}
	_, _, err := storage.StoreLogoUpload(context.Background(), svc, "projects", uuid.New(), uuid.New(), "image/png", bytes.NewReader(makeTestProjectLogoPNG(t)))
	if err != storage.ErrModerationRejected {
		t.Fatalf("got %v, want ErrModerationRejected", err)
	}
	if !svc.putCalled || !svc.delCalled {
		t.Fatalf("expected put and delete cleanup, got put=%v del=%v", svc.putCalled, svc.delCalled)
	}
	if !strings.HasPrefix(svc.putKey, "logos/projects/") {
		t.Fatalf("unexpected key: %q", svc.putKey)
	}
}

func TestServeProjectLogoRejectsMalformedSignature(t *testing.T) {
	svc := &stubLogoStorage{}
	h := NewHandler(nil, nil, nil).WithStorageService(svc).WithSigningSecret("test-secret")
	r := chi.NewRouter()
	r.Get("/api/v1/workspaces/{wsId}/projects/{projId}/logo", h.ServeLogo)

	wsID := uuid.New().String()
	projID := uuid.New().String()
	for _, query := range []string{"", "?exp=123", "?sig=abc", "?exp=123abc&sig=abc", "?exp=0&sig=abc"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID+"/projects/"+projID+"/logo"+query, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("query %q status = %d, want 403", query, rec.Code)
		}
	}
}
