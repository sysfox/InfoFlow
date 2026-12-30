package authmod

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type stubAvatarStorage struct {
	storage.Service
	providers  []storage.UsageProvider
	writeS3    bool
	modEnabled bool
	modErr     error
	modCalled  bool
	putCalled  bool
	putKey     string
	putOpts    storage.PutOptions
	delCalled  bool
	delRef     storage.ObjectRef
}

func (s *stubAvatarStorage) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}
func (s *stubAvatarStorage) IsWriteS3() bool         { return s.writeS3 }
func (s *stubAvatarStorage) ModerationEnabled() bool { return s.modEnabled }
func (s *stubAvatarStorage) BuildKey(spec storage.KeySpec) (string, error) {
	return storage.BuildKey("", spec)
}
func (s *stubAvatarStorage) PutObject(_ context.Context, key string, r io.Reader, opts storage.PutOptions) (storage.ObjectRef, int64, error) {
	if opts.MaxBytes > 0 {
		n, err := io.Copy(io.Discard, io.LimitReader(r, opts.MaxBytes+1))
		if err != nil {
			return storage.ObjectRef{}, 0, err
		}
		if n > opts.MaxBytes {
			return storage.ObjectRef{}, 0, &storage.StatusError{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    "FILE_TOO_LARGE",
				Message: "file exceeds maximum allowed size",
			}
		}
		s.putCalled = true
		s.putKey = key
		s.putOpts = opts
		backend := storage.BackendLocal
		bucket := ""
		if s.writeS3 {
			backend = storage.BackendS3
			bucket = "test-bucket"
		}
		return storage.ObjectRef{Backend: backend, Bucket: bucket, Key: key}, n, nil
	}
	s.putCalled = true
	s.putKey = key
	s.putOpts = opts
	n, err := io.Copy(io.Discard, r)
	backend := storage.BackendLocal
	bucket := ""
	if s.writeS3 {
		backend = storage.BackendS3
		bucket = "test-bucket"
	}
	return storage.ObjectRef{Backend: backend, Bucket: bucket, Key: key}, n, err
}
func (s *stubAvatarStorage) ModerateImage(_ context.Context, _ storage.ObjectRef) (storage.ModerationResult, error) {
	s.modCalled = true
	if s.modErr != nil {
		return storage.ModerationResult{Allowed: false}, s.modErr
	}
	return storage.ModerationResult{Allowed: true}, nil
}
func (s *stubAvatarStorage) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	s.delCalled = true
	s.delRef = ref
	return nil
}

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeMultipartAvatarRequest(t *testing.T, fieldName, filename, partCT string, payload []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="`+fieldName+`"; filename="`+filename+`"`)
	if partCT != "" {
		hdr.Set("Content-Type", partCT)
	}
	fw, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/me/avatar", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthCookie,
	}))
	return req
}

func TestWithStorageServiceRegistersAvatarsUsageProvider(t *testing.T) {
	svc := &stubAvatarStorage{}
	_ = NewHandler(nil, nil, nil, auth.CookieConfig{}, false).WithStorageService(svc)
	if len(svc.providers) != 1 || svc.providers[0].Name() != "avatars" {
		t.Fatalf("expected avatars UsageProvider registered, got %+v", svc.providers)
	}
	n, err := svc.providers[0].CountS3Objects(context.Background(), "bkt")
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) with nil db, got (%d, %v)", n, err)
	}
}

func TestValidateAvatarMIME(t *testing.T) {
	pngBytes := makeTestPNGBytes(t)
	gifBytes := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	webpBytes := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")

	validCases := []struct {
		name   string
		ct     string
		data   []byte
		wantCT string
		wantEx string
	}{
		{"png", "image/png", pngBytes, "image/png", ".png"},
		{"png octet-stream header", "application/octet-stream", pngBytes, "image/png", ".png"},
		{"png empty header", "", pngBytes, "image/png", ".png"},
		{"jpeg", "image/jpeg", jpegBytes, "image/jpeg", ".jpg"},
		{"gif", "image/gif", gifBytes, "image/gif", ".gif"},
		{"webp", "image/webp", webpBytes, "image/webp", ".webp"},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			ct, ext, err := validateAvatarMIME(tc.ct, tc.data)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ct != tc.wantCT || ext != tc.wantEx {
				t.Fatalf("got (%q, %q), want (%q, %q)", ct, ext, tc.wantCT, tc.wantEx)
			}
		})
	}

	invalidCases := []struct {
		name string
		ct   string
		data []byte
	}{
		{"empty", "image/png", nil},
		{"svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"svg spoofed as png", "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"html", "text/html", []byte(`<html><body>hi</body></html>`)},
		{"xml", "application/xml", []byte(`<?xml version="1.0"?><a/>`)},
		{"claimed jpeg but png bytes", "image/jpeg", pngBytes},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := validateAvatarMIME(tc.ct, tc.data); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestUploadAvatarGuardsAndModerationRejectDeletesObject(t *testing.T) {
	pngBytes := makeTestPNGBytes(t)

	t.Run("nil storage returns 503 STORAGE_NOT_CONFIGURED", func(t *testing.T) {
		h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false)
		rec := httptest.NewRecorder()
		h.UploadAvatar(rec, makeMultipartAvatarRequest(t, "file", "a.png", "image/png", pngBytes))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"STORAGE_NOT_CONFIGURED"`) {
			t.Fatalf("got %d %s, want 503 STORAGE_NOT_CONFIGURED", rec.Code, rec.Body.String())
		}
	})

	t.Run("oversized avatar returns 413 FILE_TOO_LARGE", func(t *testing.T) {
		svc := &stubAvatarStorage{}
		h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false).WithStorageService(svc)
		big := make([]byte, maxAvatarBytes+4096)
		copy(big, pngBytes)
		rec := httptest.NewRecorder()
		h.UploadAvatar(rec, makeMultipartAvatarRequest(t, "file", "big.png", "image/png", big))
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"FILE_TOO_LARGE"`) {
			t.Fatalf("got %d %s, want 413 FILE_TOO_LARGE", rec.Code, rec.Body.String())
		}
		if svc.putCalled {
			t.Fatal("oversized upload must not commit PutObject")
		}

		huge := make([]byte, maxAvatarBytes+(1<<17))
		copy(huge, pngBytes)
		recHuge := httptest.NewRecorder()
		h.UploadAvatar(recHuge, makeMultipartAvatarRequest(t, "file", "huge.png", "image/png", huge))
		if recHuge.Code != http.StatusRequestEntityTooLarge || !strings.Contains(recHuge.Body.String(), `"FILE_TOO_LARGE"`) {
			t.Fatalf("huge got %d %s, want 413 FILE_TOO_LARGE", recHuge.Code, recHuge.Body.String())
		}
	})

	t.Run("moderation rejection deletes uploaded S3 object and returns 422", func(t *testing.T) {
		svc := &stubAvatarStorage{
			writeS3:    true,
			modEnabled: true,
			modErr:     storage.ErrModerationRejected,
		}
		h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false).WithStorageService(svc)
		rec := httptest.NewRecorder()
		h.UploadAvatar(rec, makeMultipartAvatarRequest(t, "file", "bad.png", "image/png", pngBytes))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"CONTENT_MODERATION_REJECTED"`) {
			t.Fatalf("got %d %s, want 422 CONTENT_MODERATION_REJECTED", rec.Code, rec.Body.String())
		}
		if !svc.putCalled || !svc.modCalled || !svc.delCalled {
			t.Fatalf("expected put=%v mod=%v del=%v all true", svc.putCalled, svc.modCalled, svc.delCalled)
		}
		if !strings.HasPrefix(svc.putKey, "avatars/") || !strings.HasSuffix(svc.putKey, ".png") {
			t.Fatalf("unexpected avatar key: %q", svc.putKey)
		}
	})

	t.Run("moderation unavailable deletes uploaded S3 object and returns 503", func(t *testing.T) {
		svc := &stubAvatarStorage{
			writeS3:    true,
			modEnabled: true,
			modErr:     storage.ErrModerationUnavailable,
		}
		h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false).WithStorageService(svc)
		rec := httptest.NewRecorder()
		h.UploadAvatar(rec, makeMultipartAvatarRequest(t, "file", "a.png", "image/png", pngBytes))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"MODERATION_UNAVAILABLE"`) {
			t.Fatalf("got %d %s, want 503 MODERATION_UNAVAILABLE", rec.Code, rec.Body.String())
		}
		if !svc.delCalled {
			t.Fatal("expected DeleteObject cleanup on moderation unavailable")
		}
	})
}

func TestServeAvatarRejectsMissingOrMalformedSignature(t *testing.T) {
	svc := &stubAvatarStorage{}
	h := NewHandler(nil, nil, nil, auth.CookieConfig{}, false).WithStorageService(svc).WithSigningSecret("test-secret")

	r := chi.NewRouter()
	r.Get("/api/v1/users/{userId}/avatar", h.ServeAvatar)

	uid := uuid.New().String()
	for _, query := range []string{"", "?exp=123", "?sig=abc", "?exp=123abc&sig=abc", "?exp=0&sig=abc"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/users/"+uid+"/avatar"+query, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("query %q status = %d, want 403", query, rec.Code)
		}
	}
}
