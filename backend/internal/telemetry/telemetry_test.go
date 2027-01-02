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
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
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

func TestHTTPCollectorSkipsSSEStreams(t *testing.T) {
	col := NewHTTPCollector(20 * time.Millisecond)
	r := chi.NewRouter()
	r.Use(col.Middleware)
	r.Get("/api/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		time.Sleep(40 * time.Millisecond)
	})
	r.Get("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	})

	for _, p := range []string{"/api/events", "/api/ping"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
	}

	snap := col.Snapshot(false)
	if snap.TotalRequests != 1 {
		t.Fatalf("expected SSE stream to be excluded from total requests, got %d", snap.TotalRequests)
	}
	if snap.SlowRequests != 0 {
		t.Fatalf("expected SSE stream to be excluded from slow requests, got %d", snap.SlowRequests)
	}
	if snap.LatencyP99MS >= 20 {
		t.Fatalf("expected SSE stream not to skew P99 (<20ms), got %.2f", snap.LatencyP99MS)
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

func TestComputePeriodWindowAndIsScheduleDue(t *testing.T) {
	now := time.Date(2026, 12, 30, 3, 15, 0, 0, time.UTC) // Wednesday

	dailyKey, dStart, dEnd, _ := ComputePeriodWindow(PeriodDaily, now)
	if dailyKey != "daily:2026-12-29" {
		t.Fatalf("unexpected daily key: %q", dailyKey)
	}
	if !dStart.Equal(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)) || !dEnd.Equal(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected daily window: %v -> %v", dStart, dEnd)
	}

	weeklyKey, wStart, wEnd, _ := ComputePeriodWindow(PeriodWeekly, now)
	if !strings.HasPrefix(weeklyKey, "weekly:2026-W") {
		t.Fatalf("unexpected weekly key: %q", weeklyKey)
	}
	if wEnd.Sub(wStart) != 7*24*time.Hour {
		t.Fatalf("weekly window must be 7 days, got %v", wEnd.Sub(wStart))
	}

	monthlyKey, mStart, mEnd, _ := ComputePeriodWindow(PeriodMonthly, now)
	if monthlyKey != "monthly:2026-11" {
		t.Fatalf("unexpected monthly key: %q", monthlyKey)
	}
	if mStart.Day() != 1 || mEnd.Day() != 1 || mEnd.Month() != time.December {
		t.Fatalf("unexpected monthly window: %v -> %v", mStart, mEnd)
	}

	cfg := DefaultScheduleSettings()
	due, key, _, _, _ := IsScheduleDue(cfg, now)
	if !due || key != "daily:2026-12-29" {
		t.Fatalf("expected daily schedule due at 03:15 UTC, got due=%v key=%q", due, key)
	}

	// Already completed this period -> NOT due.
	cfg.LastPeriodKey = "daily:2026-12-29"
	cfg.LastStatus = ReportStatusCompleted
	if due, _, _, _, _ := IsScheduleDue(cfg, now); due {
		t.Fatal("expected already completed period not to be due")
	}

	// Before configured hour -> NOT due.
	cfg.LastPeriodKey = ""
	if due, _, _, _, _ := IsScheduleDue(cfg, time.Date(2026, 12, 30, 1, 59, 0, 0, time.UTC)); due {
		t.Fatal("expected schedule before run_hour_utc not to be due")
	}

	// Disabled -> NOT due.
	cfg.Enabled = false
	if due, _, _, _, _ := IsScheduleDue(cfg, now); due {
		t.Fatal("expected disabled schedule not to be due")
	}

	// Validation bounds
	if err := ValidateScheduleSettings(ScheduleSettings{PeriodType: "hourly", RunHourUTC: 2, RetentionDays: 30, RunDayOfMonth: 1}); err == nil {
		t.Fatal("expected invalid period_type error")
	}
	if err := ValidateScheduleSettings(ScheduleSettings{PeriodType: PeriodMonthly, RunHourUTC: 2, RetentionDays: 30, RunDayOfMonth: 31}); err == nil {
		t.Fatal("expected day_of_month > 28 error")
	}
}

func TestManualReportConcurrencyGuard(t *testing.T) {
	rep := NewReporter(ReportOptions{}, NewLogStats(), NewHTTPCollector(100*time.Millisecond), nil, nil, nil, nil)
	rep.manualRunning.Store(true)
	_, err := rep.GenerateReport(context.Background(), GenerateOptions{Trigger: ReportTriggerManual})
	if err != ErrReportAlreadyRunning {
		t.Fatalf("expected ErrReportAlreadyRunning, got %v", err)
	}
	rep.manualRunning.Store(false)
	stored, err := rep.GenerateReport(context.Background(), GenerateOptions{Trigger: ReportTriggerManual})
	if err != nil {
		t.Fatalf("expected manual report to succeed, got %v", err)
	}
	if stored.Status != ReportStatusCompleted || stored.PeriodType != PeriodManual {
		t.Fatalf("unexpected stored report: %+v", stored)
	}
}

type stubReportStorage struct {
	storage.Service
	providers []storage.UsageProvider
	puts      map[string]string
	deleted   []string
}

func (s *stubReportStorage) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}

func (s *stubReportStorage) IsWriteS3() bool { return true }

func (s *stubReportStorage) BuildKey(spec storage.KeySpec) (string, error) {
	return storage.BuildKey("", spec)
}

func (s *stubReportStorage) PutObject(_ context.Context, key string, r io.Reader, _ storage.PutOptions) (storage.ObjectRef, int64, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return storage.ObjectRef{}, 0, err
	}
	s.puts[key] = string(b)
	return storage.ObjectRef{Backend: storage.BackendS3, Bucket: "test-bucket", Key: key}, int64(len(b)), nil
}

func (s *stubReportStorage) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	s.deleted = append(s.deleted, ref.Key)
	return nil
}

func TestGenerateReportUploadsToCOS(t *testing.T) {
	reportDir := t.TempDir()
	stub := &stubReportStorage{puts: map[string]string{}}
	rep := NewReporter(ReportOptions{ReportDir: reportDir}, NewLogStats(), NewHTTPCollector(100*time.Millisecond), nil, nil, nil, nil)
	rep.WithStorage(stub)

	if len(stub.providers) != 1 || stub.providers[0].Name() != "reports" {
		t.Fatalf("expected reports usage provider to be registered, got %+v", stub.providers)
	}

	stored, err := rep.GenerateReport(context.Background(), GenerateOptions{Trigger: ReportTriggerManual})
	if err != nil {
		t.Fatalf("GenerateReport failed: %v", err)
	}
	if stored.StorageBackend != storage.BackendS3 || stored.StorageBucket != "test-bucket" {
		t.Fatalf("expected S3 report metadata, got %+v", stored)
	}
	if !strings.HasSuffix(stored.StorageKeyMD, ".md") || !strings.HasSuffix(stored.StorageKeyJSON, ".json") {
		t.Fatalf("expected both .md and .json COS keys, got md=%q json=%q", stored.StorageKeyMD, stored.StorageKeyJSON)
	}
	if _, ok := stub.puts[stored.StorageKeyMD]; !ok {
		t.Fatalf("missing uploaded markdown key %q", stored.StorageKeyMD)
	}
	if _, ok := stub.puts[stored.StorageKeyJSON]; !ok {
		t.Fatalf("missing uploaded json key %q", stored.StorageKeyJSON)
	}
	entries, err := os.ReadDir(reportDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no local report files when COS succeeded, found %d", len(entries))
	}

	rep.deleteReportObjects(context.Background(), stored.StorageBackend, stored.StorageBucket, stored.StorageKeyMD, stored.StorageKeyJSON)
	if len(stub.deleted) != 2 {
		t.Fatalf("expected 2 deleted COS keys, got %v", stub.deleted)
	}
}
