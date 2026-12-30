package workspace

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
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type stubLogoStorage struct {
	storage.Service
	providers  []storage.UsageProvider
	writeS3    bool
	modEnabled bool
	modErr     error
	putCalled  bool
	putKey     string
	delCalled  bool
	delRef     storage.ObjectRef
}

func (s *stubLogoStorage) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}
func (s *stubLogoStorage) ModerationEnabled() bool { return s.modEnabled }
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
func (s *stubLogoStorage) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	s.delCalled = true
	s.delRef = ref
	return nil
}

func makeTestLogoPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{R: 50, G: 100, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWithStorageServiceRegistersWorkspaceLogosUsageProvider(t *testing.T) {
	svc := &stubLogoStorage{}
	_ = NewHandler(nil, nil, nil, auth.CookieConfig{}, nil).WithStorageService(svc)
	if len(svc.providers) != 1 || svc.providers[0].Name() != "workspace_logos" {
		t.Fatalf("expected workspace_logos UsageProvider, got %+v", svc.providers)
	}
	n, err := svc.providers[0].CountS3Objects(context.Background(), "bkt")
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) with nil db, got (%d, %v)", n, err)
	}
}

func TestStoreWorkspaceLogoUploadGuards(t *testing.T) {
	pngBytes := makeTestLogoPNG(t)

	t.Run("oversized logo returns 413", func(t *testing.T) {
		svc := &stubLogoStorage{}
		big := make([]byte, storage.MaxLogoBytes+1024)
		copy(big, pngBytes)
		_, _, err := storage.StoreLogoUpload(context.Background(), svc, "workspaces", uuid.New(), uuid.New(), "image/png", bytes.NewReader(big))
		if err == nil || !strings.Contains(err.Error(), "maximum allowed size") {
			t.Fatalf("expected size error, got %v", err)
		}
		if svc.putCalled {
			t.Fatal("oversized upload must not commit PutObject")
		}
	})

	t.Run("moderation rejection deletes uploaded S3 object", func(t *testing.T) {
		svc := &stubLogoStorage{writeS3: true, modEnabled: true, modErr: storage.ErrModerationRejected}
		_, _, err := storage.StoreLogoUpload(context.Background(), svc, "workspaces", uuid.New(), uuid.New(), "image/png", bytes.NewReader(pngBytes))
		if err != storage.ErrModerationRejected {
			t.Fatalf("got %v, want ErrModerationRejected", err)
		}
		if !svc.putCalled || !svc.delCalled {
			t.Fatalf("expected put and delete cleanup, got put=%v del=%v", svc.putCalled, svc.delCalled)
		}
		if !strings.HasPrefix(svc.putKey, "logos/workspaces/") {
			t.Fatalf("unexpected key: %q", svc.putKey)
		}
	})
}

func TestServeWorkspaceLogoRejectsMalformedSignature(t *testing.T) {
	svc := &stubLogoStorage{}
	h := NewHandler(nil, nil, nil, auth.CookieConfig{}, nil).WithStorageService(svc).WithSigningSecret("test-secret")
	r := chi.NewRouter()
	r.Get("/api/v1/workspaces/{wsId}/logo", h.ServeLogo)

	wsID := uuid.New().String()
	for _, query := range []string{"", "?exp=123", "?sig=abc", "?exp=123abc&sig=abc", "?exp=0&sig=abc"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID+"/logo"+query, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("query %q status = %d, want 403", query, rec.Code)
		}
	}
}
