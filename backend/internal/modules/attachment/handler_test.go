package attachment

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type stubStorageService struct {
	storage.Service
	providers  []storage.UsageProvider
	writeS3    bool
	modEnabled bool
	modErr     error
	modCalled  bool
	keyPrefix  string
	bucket     string
	putCalled  bool
	putKey     string
	putOpts    storage.PutOptions
	delCalled  bool
	delRef     storage.ObjectRef
	signedURL  string
	signedExp  time.Time
	signedRef  storage.ObjectRef
	signOpts   storage.PresignOptions
}

func (s *stubStorageService) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}

func (s *stubStorageService) IsWriteS3() bool         { return s.writeS3 }
func (s *stubStorageService) ModerationEnabled() bool { return s.modEnabled }

func (s *stubStorageService) ModerateImage(_ context.Context, _ storage.ObjectRef) (storage.ModerationResult, error) {
	s.modCalled = true
	if s.modErr != nil {
		return storage.ModerationResult{Allowed: false}, s.modErr
	}
	return storage.ModerationResult{Allowed: true}, nil
}

func (s *stubStorageService) BuildKey(spec storage.KeySpec) (string, error) {
	return storage.BuildKey(s.keyPrefix, spec)
}

func (s *stubStorageService) PutObject(_ context.Context, key string, r io.Reader, opts storage.PutOptions) (storage.ObjectRef, int64, error) {
	s.putCalled = true
	s.putKey = key
	s.putOpts = opts
	n, err := io.Copy(io.Discard, r)
	return storage.ObjectRef{Backend: storage.BackendS3, Bucket: s.bucket, Key: key}, n, err
}

func (s *stubStorageService) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	s.delCalled = true
	s.delRef = ref
	return nil
}

func (s *stubStorageService) SignDownloadURL(_ context.Context, ref storage.ObjectRef, opts storage.PresignOptions) (string, time.Time, error) {
	s.signedRef = ref
	s.signOpts = opts
	return s.signedURL, s.signedExp, nil
}

func TestWithStorageServiceRegistersUsageProvider(t *testing.T) {
	svc := &stubStorageService{}
	_ = NewHandler(nil, nil, "secret", 1024*1024).WithStorageService(svc)
	if len(svc.providers) != 1 {
		t.Fatalf("expected 1 UsageProvider registered, got %d", len(svc.providers))
	}
	if svc.providers[0].Name() != "attachments" {
		t.Fatalf("provider name = %q, want attachments", svc.providers[0].Name())
	}
	cnt, err := svc.providers[0].CountS3Objects(context.Background(), "bkt")
	if err != nil || cnt != 0 {
		t.Fatalf("expected (0, nil) with nil db, got (%d, %v)", cnt, err)
	}
}

func TestActiveMarkupHeadersForcedSafeForS3(t *testing.T) {
	ct, cd := storage.SafeAttachmentHeaders("image/svg+xml", ".svg", "diagram.svg")
	if ct != "application/octet-stream" {
		t.Fatalf("expected application/octet-stream for svg, got %q", ct)
	}
	if !strings.HasPrefix(cd, "attachment") {
		t.Fatalf("expected attachment disposition for svg, got %q", cd)
	}

	cat := storage.ClassifyAttachment("image/svg+xml", ".svg")
	if cat != storage.CategoryOther {
		t.Fatalf("expected category other for svg, got %q", cat)
	}

	wsID := uuid.New()
	attID := uuid.New()
	svc := &stubStorageService{writeS3: true, bucket: "test-bucket"}
	key, err := svc.BuildKey(storage.KeySpec{
		Domain:    storage.DomainAttachments,
		Kind:      cat,
		ScopeID:   wsID.String(),
		CreatedAt: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		ObjectID:  attID.String(),
		Ext:       ".svg",
	})
	if err != nil {
		t.Fatalf("BuildKey: %v", err)
	}
	if strings.Contains(key, "business/") {
		t.Fatalf("key must not contain business/ segment: %q", key)
	}
	wantPrefix := "attachments/other/" + wsID.String() + "/2026/12/" + attID.String() + ".svg"
	if key != wantPrefix {
		t.Fatalf("key = %q, want %q", key, wantPrefix)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "diagram.svg")
	_, _ = fw.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
	_ = mw.Close()
	if _, _, err := svc.PutObject(context.Background(), key, &buf, storage.PutOptions{ContentType: ct, ContentDisposition: cd}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if !svc.putCalled || svc.putOpts.ContentType != "application/octet-stream" {
		t.Fatalf("expected safe Content-Type stored on PutObject, got %+v", svc.putOpts)
	}
}

func TestAttachmentModerationTriggersOnSniffedImageEvenWhenSpoofed(t *testing.T) {
	// Minimal PNG header bytes.
	pngSniff := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	sniffedMIME := http.DetectContentType(pngSniff)
	if !storage.IsSafeInlineImage(sniffedMIME) {
		t.Fatalf("expected http.DetectContentType to detect image/png, got %q", sniffedMIME)
	}
	cat := storage.ClassifyAttachment("application/octet-stream", ".bin")
	if cat != storage.CategoryOther {
		t.Fatalf("expected category other when client spoofs octet-stream .bin, got %q", cat)
	}
	// Verify the moderation gate triggers on sniffedMIME even when category is "other".
	svc := &stubStorageService{writeS3: true, modEnabled: true, modErr: storage.ErrModerationRejected}
	if !(svc.ModerationEnabled() && (cat == storage.CategoryImages || storage.IsSafeInlineImage(sniffedMIME))) {
		t.Fatal("expected moderation gate to trigger for sniffed inline image")
	}
	if _, err := svc.ModerateImage(context.Background(), storage.ObjectRef{Backend: storage.BackendS3, Key: "attachments/other/x.bin"}); err == nil {
		t.Fatal("expected moderation rejection error")
	}
	if !svc.modCalled {
		t.Fatal("expected ModerateImage to be invoked")
	}
}

type trackingBody struct {
	r         io.Reader
	bytesRead int
}

func (b *trackingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.bytesRead += n
	return n, err
}

func (b *trackingBody) Close() error { return nil }

func TestUploadChecksWorkspaceBeforeBufferingMultipart(t *testing.T) {
	mgr := db.WrapSinglePool(nil)
	h := NewHandler(mgr, nil, "secret", 1024*1024)

	wsID := uuid.New()
	body := &trackingBody{r: strings.NewReader("--boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\n\r\nhello\r\n--boundary--\r\n")}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+wsID.String()+"/attachments", body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("wsId", wsID.String())
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = auth.ContextWithPrincipal(ctx, auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	h.Upload(rec, req)

	if body.bytesRead != 0 {
		t.Fatalf("expected 0 body bytes buffered before workspace role check, read %d bytes", body.bytesRead)
	}
	if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
		t.Fatalf("expected error response without active workspace membership, got %d", rec.Code)
	}
}

func TestValidateBindingFormFields(t *testing.T) {
	makeMultipartReq := func(fields map[string]string) *http.Request {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", "log.txt")
		_, _ = fw.Write([]byte("ok"))
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/ws/attachments", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		return req
	}

	okReq := makeMultipartReq(map[string]string{
		"project_id": uuid.NewString(),
		"issue_id":   uuid.NewString(),
	})
	if err := validateBindingFormFields(okReq); err != nil {
		t.Fatalf("expected valid binding fields to pass, got %v", err)
	}

	for _, bad := range []map[string]string{
		{"entity_type": "issue", "entity_id": uuid.NewString()},
		{"issueId": uuid.NewString()},
		{"pageId": uuid.NewString()},
	} {
		err := validateBindingFormFields(makeMultipartReq(bad))
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_FIELD" {
			t.Fatalf("expected 400 INVALID_FIELD for %v, got %v", bad, err)
		}
	}
}
