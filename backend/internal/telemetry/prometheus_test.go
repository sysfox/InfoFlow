package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPrometheusHandlerFailClosedAuth(t *testing.T) {
	h := NewPrometheusHandler(PrometheusOptions{})
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("expected WWW-Authenticate header on 401")
	}
}

func TestPrometheusHandlerBearerAndExposition(t *testing.T) {
	collector := NewHTTPCollector(200 * time.Millisecond)
	collector.Record("GET /api/v1/issues", http.StatusOK, 10*time.Millisecond)
	collector.Record("GET /api/v1/issues", http.StatusTooManyRequests, 5*time.Millisecond)
	collector.Record("POST /api/v1/login", http.StatusUnauthorized, 300*time.Millisecond)
	collector.Record("GET /api/v1/boom", http.StatusInternalServerError, 50*time.Millisecond)

	h := NewPrometheusHandler(PrometheusOptions{
		Collector:   collector,
		BearerToken: "secret-scrape-token",
		RuntimeFunc: func() RuntimeMetricsSnapshot {
			return RuntimeMetricsSnapshot{
				SSEConnections:    12,
				DBState:           "primary_active",
				DBFailovers:       2,
				RedisFallbackHits: 7,
			}
		},
	})

	t.Run("wrong bearer token rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer wrong")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("valid bearer token returns prometheus text format", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer secret-scrape-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
			t.Fatalf("Content-Type = %q, want text/plain; version=0.0.4", ct)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`infoflow_http_requests_total{class="2xx"} 1`,
			`infoflow_http_requests_total{class="4xx"} 2`,
			`infoflow_http_requests_total{class="5xx"} 1`,
			`infoflow_http_auth_errors_total 1`,
			`infoflow_http_rate_limited_total 1`,
			`infoflow_http_slow_requests_total 1`,
			`infoflow_http_request_duration_ms{quantile="0.5"}`,
			`infoflow_http_request_duration_ms{quantile="0.95"}`,
			`infoflow_http_request_duration_ms{quantile="0.99"}`,
			`go_goroutines `,
			`go_memstats_heap_alloc_bytes `,
			`go_memstats_gc_completed_cycles_total `,
			`infoflow_sse_connections 12`,
			`infoflow_db_state{state="primary_active"} 1`,
			`infoflow_db_failovers_total 2`,
			`infoflow_redis_fallback_hits_total 7`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("metrics output missing %q", want)
			}
		}
		// Scrape must not reset collector counters.
		if got := collector.Snapshot(false).TotalRequests; got != 4 {
			t.Fatalf("collector reset after scrape: got total=%d, want 4", got)
		}
	})

	t.Run("authorize callback allows system admin", func(t *testing.T) {
		ah := NewPrometheusHandler(PrometheusOptions{
			Authorize: func(r *http.Request) bool { return r.Header.Get("X-Admin") == "1" },
		})
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("X-Admin", "1")
		rec := httptest.NewRecorder()
		ah.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("method not allowed for POST", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer secret-scrape-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})
}

func TestEscapePromLabel(t *testing.T) {
	got := escapePromLabel("GET \"/a\\b\"\n")
	want := `GET \"/a\\b\"\n`
	if got != want {
		t.Fatalf("escapePromLabel = %q, want %q", got, want)
	}
}
