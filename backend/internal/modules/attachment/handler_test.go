package attachment

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
)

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
