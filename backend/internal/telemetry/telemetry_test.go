package telemetry

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/infoflow/infoflow/backend/internal/redisx"
)

func TestLogStatsHandlerCountsAndReset(t *testing.T) {
	var buf bytes.Buffer
	stats := NewLogStats()
	handler := NewLogStatsHandler(stats, slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	logger := slog.New(handler).With("component", "test")

	logger.Debug("dbg")
	logger.Info("inf")
	logger.Warn("careful", "err", "minor")
	for i := 0; i < maxRecentEvents+5; i++ {
		logger.WithGroup("grp").Error("boom", "err", "disk full")
	}

	snap := stats.Snapshot(true)
	if snap.Debug != 1 || snap.Info != 1 || snap.Warn != 1 || snap.Error != maxRecentEvents+5 {
		t.Fatalf("unexpected log counts: %+v", snap)
	}
	if len(snap.RecentEvents) != maxRecentEvents {
		t.Fatalf("expected ring buffer capped at %d, got %d", maxRecentEvents, len(snap.RecentEvents))
	}
	if len(snap.TopErrors) == 0 || snap.TopErrors[0].Message != "boom" {
		t.Fatalf("unexpected TopErrors: %+v", snap.TopErrors)
	}

	after := stats.Snapshot(false)
	if after.Error != 0 || after.Info != 0 || len(after.RecentEvents) != 0 {
		t.Fatalf("expected reset snapshot to be empty, got %+v", after)
	}
}

func TestHTTPCollectorMiddlewareAndPercentiles(t *testing.T) {
	col := NewHTTPCollector(50 * time.Millisecond)
	r := chi.NewRouter()
	r.Use(col.Middleware)
	r.Get("/api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/api/fail", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	for _, p := range []string{"/api/items/1", "/api/items/2", "/api/items/3", "/api/fail", "/healthz"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
	}
	col.Record("GET /api/slow", http.StatusOK, 120*time.Millisecond)
	col.Record("GET /api/auth", http.StatusUnauthorized, 5*time.Millisecond)
	col.Record("GET /api/rl", http.StatusTooManyRequests, 2*time.Millisecond)

	snap := col.Snapshot(false)
	if snap.TotalRequests != 7 { // /healthz skipped
		t.Fatalf("expected 7 tracked requests, got %d", snap.TotalRequests)
	}
	if snap.Status5xx != 1 || snap.AuthErrors != 1 || snap.RateLimited != 1 || snap.SlowRequests != 1 {
		t.Fatalf("unexpected status buckets: %+v", snap)
	}
	if snap.TopRoutes[0].Route != "GET /api/items/{id}" || snap.TopRoutes[0].Count != 3 {
		t.Fatalf("expected route pattern grouping for items, got %+v", snap.TopRoutes)
	}
	if snap.LatencyP99MS < 100 {
		t.Fatalf("expected P99 >= 100ms, got %.2f", snap.LatencyP99MS)
	}
}

func TestReportMarkdownAndWebhookSignature(t *testing.T) {
	secret := "super-secret"
	var gotSig string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-InfoFlow-Signature-256")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	rdb, _ := redisx.ConnectOptional(context.Background(), "", redisx.Options{})
	rep := NewReporter(ReportOptions{
		ReportDir:     t.TempDir(),
		WebhookURL:    srv.URL,
		WebhookSecret: secret,
	}, NewLogStats(), NewHTTPCollector(100*time.Millisecond), nil, rdb, nil, func() int64 { return 4 })

	stored, err := rep.GenerateAndDispatch(context.Background(), ReportTriggerManual, true)
	if err != nil {
		t.Fatalf("GenerateAndDispatch failed: %v", err)
	}
	if stored.WebhookStatus != "delivered" {
		t.Fatalf("expected webhook_status=delivered, got %s (%s)", stored.WebhookStatus, stored.WebhookError)
	}
	if !strings.Contains(stored.SummaryMarkdown, "# InfoFlow Operational Report") {
		t.Fatalf("markdown missing header: %s", stored.SummaryMarkdown)
	}
	if stored.Payload.Runtime.ActiveSSE != 4 {
		t.Fatalf("expected ActiveSSE=4, got %d", stored.Payload.Runtime.ActiveSSE)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("signature mismatch: got %q want %q", gotSig, wantSig)
	}
}
