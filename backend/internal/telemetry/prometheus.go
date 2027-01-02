package telemetry

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"net/http"
	"runtime"
	"strings"
)

const prometheusContentType = "text/plain; version=0.0.4; charset=utf-8"

// RuntimeMetricsSnapshot carries optional runtime subsystem metrics supplied by the server.
type RuntimeMetricsSnapshot struct {
	SSEConnections     int64
	DBState            string
	DBFailovers        int64
	RedisFallbackHits  int64
}

// PrometheusOptions configures the zero-dependency Prometheus exposition handler.
// At least one of BearerToken or Authorize must pass for a request to be served;
// otherwise the handler fails closed with HTTP 401 Unauthorized.
type PrometheusOptions struct {
	Collector   *HTTPCollector
	BearerToken string
	Authorize   func(*http.Request) bool
	RuntimeFunc func() RuntimeMetricsSnapshot
}

// PrometheusHandler serves metrics in Prometheus text exposition format (0.0.4).
type PrometheusHandler struct {
	opts PrometheusOptions
}

// NewPrometheusHandler creates a new PrometheusHandler.
func NewPrometheusHandler(opts PrometheusOptions) *PrometheusHandler {
	return &PrometheusHandler{opts: opts}
}

func (h *PrometheusHandler) authorized(r *http.Request) bool {
	if token := strings.TrimSpace(h.opts.BearerToken); token != "" {
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if len(authHeader) > len(prefix) && strings.EqualFold(authHeader[:len(prefix)], prefix) {
			candidate := strings.TrimSpace(authHeader[len(prefix):])
			if subtle.ConstantTimeCompare([]byte(candidate), []byte(token)) == 1 {
				return true
			}
		}
	}
	if h.opts.Authorize != nil && h.opts.Authorize(r) {
		return true
	}
	return false
}

// ServeHTTP writes Prometheus metrics when authorized, failing closed otherwise.
func (h *PrometheusHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var httpSnap HTTPMetricsSnapshot
	if h.opts.Collector != nil {
		// Never reset collector state during Prometheus scraping.
		httpSnap = h.opts.Collector.Snapshot(false)
	}

	var rtSnap RuntimeMetricsSnapshot
	if h.opts.RuntimeFunc != nil {
		rtSnap = h.opts.RuntimeFunc()
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	body := formatPrometheus(httpSnap, rtSnap, ms, runtime.NumGoroutine())

	w.Header().Set("Content-Type", prometheusContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func escapePromLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return v
}

func formatPrometheus(hs HTTPMetricsSnapshot, rs RuntimeMetricsSnapshot, ms runtime.MemStats, goroutines int) []byte {
	var b bytes.Buffer

	fmt.Fprintln(&b, "# HELP infoflow_http_requests_total Total HTTP requests by status class.")
	fmt.Fprintln(&b, "# TYPE infoflow_http_requests_total counter")
	fmt.Fprintf(&b, "infoflow_http_requests_total{class=\"2xx\"} %d\n", hs.Status2xx)
	fmt.Fprintf(&b, "infoflow_http_requests_total{class=\"3xx\"} %d\n", hs.Status3xx)
	fmt.Fprintf(&b, "infoflow_http_requests_total{class=\"4xx\"} %d\n", hs.Status4xx)
	fmt.Fprintf(&b, "infoflow_http_requests_total{class=\"5xx\"} %d\n", hs.Status5xx)

	fmt.Fprintln(&b, "# HELP infoflow_http_auth_errors_total Total HTTP 401/403 responses.")
	fmt.Fprintln(&b, "# TYPE infoflow_http_auth_errors_total counter")
	fmt.Fprintf(&b, "infoflow_http_auth_errors_total %d\n", hs.AuthErrors)

	fmt.Fprintln(&b, "# HELP infoflow_http_rate_limited_total Total HTTP 429 responses.")
	fmt.Fprintln(&b, "# TYPE infoflow_http_rate_limited_total counter")
	fmt.Fprintf(&b, "infoflow_http_rate_limited_total %d\n", hs.RateLimited)

	fmt.Fprintln(&b, "# HELP infoflow_http_slow_requests_total Total slow HTTP requests.")
	fmt.Fprintln(&b, "# TYPE infoflow_http_slow_requests_total counter")
	fmt.Fprintf(&b, "infoflow_http_slow_requests_total %d\n", hs.SlowRequests)

	fmt.Fprintln(&b, "# HELP infoflow_http_request_duration_ms HTTP request latency quantiles in milliseconds.")
	fmt.Fprintln(&b, "# TYPE infoflow_http_request_duration_ms summary")
	fmt.Fprintf(&b, "infoflow_http_request_duration_ms{quantile=\"0.5\"} %.2f\n", hs.LatencyP50MS)
	fmt.Fprintf(&b, "infoflow_http_request_duration_ms{quantile=\"0.95\"} %.2f\n", hs.LatencyP95MS)
	fmt.Fprintf(&b, "infoflow_http_request_duration_ms{quantile=\"0.99\"} %.2f\n", hs.LatencyP99MS)
	fmt.Fprintf(&b, "infoflow_http_request_duration_ms_count %d\n", hs.TotalRequests)

	if len(hs.TopRoutes) > 0 {
		fmt.Fprintln(&b, "# HELP infoflow_http_route_requests_total HTTP requests by top route pattern.")
		fmt.Fprintln(&b, "# TYPE infoflow_http_route_requests_total counter")
		for _, rm := range hs.TopRoutes {
			lbl := escapePromLabel(rm.Route)
			fmt.Fprintf(&b, "infoflow_http_route_requests_total{route=\"%s\"} %d\n", lbl, rm.Count)
		}
	}
	if len(hs.ErrorRoutes) > 0 {
		fmt.Fprintln(&b, "# HELP infoflow_http_route_errors_total HTTP 4xx/5xx responses by route pattern.")
		fmt.Fprintln(&b, "# TYPE infoflow_http_route_errors_total counter")
		for _, rm := range hs.ErrorRoutes {
			lbl := escapePromLabel(rm.Route)
			fmt.Fprintf(&b, "infoflow_http_route_errors_total{route=\"%s\"} %d\n", lbl, rm.Errors)
		}
	}

	fmt.Fprintln(&b, "# HELP go_goroutines Number of goroutines that currently exist.")
	fmt.Fprintln(&b, "# TYPE go_goroutines gauge")
	fmt.Fprintf(&b, "go_goroutines %d\n", goroutines)

	fmt.Fprintln(&b, "# HELP go_memstats_alloc_bytes Number of bytes allocated and still in use.")
	fmt.Fprintln(&b, "# TYPE go_memstats_alloc_bytes gauge")
	fmt.Fprintf(&b, "go_memstats_alloc_bytes %d\n", ms.Alloc)

	fmt.Fprintln(&b, "# HELP go_memstats_heap_alloc_bytes Number of heap bytes allocated and still in use.")
	fmt.Fprintln(&b, "# TYPE go_memstats_heap_alloc_bytes gauge")
	fmt.Fprintf(&b, "go_memstats_heap_alloc_bytes %d\n", ms.HeapAlloc)

	fmt.Fprintln(&b, "# HELP go_memstats_heap_inuse_bytes Number of heap bytes that are in use.")
	fmt.Fprintln(&b, "# TYPE go_memstats_heap_inuse_bytes gauge")
	fmt.Fprintf(&b, "go_memstats_heap_inuse_bytes %d\n", ms.HeapInuse)

	fmt.Fprintln(&b, "# HELP go_memstats_sys_bytes Number of bytes obtained from system.")
	fmt.Fprintln(&b, "# TYPE go_memstats_sys_bytes gauge")
	fmt.Fprintf(&b, "go_memstats_sys_bytes %d\n", ms.Sys)

	fmt.Fprintln(&b, "# HELP go_memstats_gc_completed_cycles_total Number of completed GC cycles.")
	fmt.Fprintln(&b, "# TYPE go_memstats_gc_completed_cycles_total counter")
	fmt.Fprintf(&b, "go_memstats_gc_completed_cycles_total %d\n", ms.NumGC)

	fmt.Fprintln(&b, "# HELP infoflow_sse_connections Active SSE client connections.")
	fmt.Fprintln(&b, "# TYPE infoflow_sse_connections gauge")
	fmt.Fprintf(&b, "infoflow_sse_connections %d\n", rs.SSEConnections)

	dbState := strings.TrimSpace(rs.DBState)
	if dbState == "" {
		dbState = "unknown"
	}
	fmt.Fprintln(&b, "# HELP infoflow_db_state Current active database failover state (1 = active).")
	fmt.Fprintln(&b, "# TYPE infoflow_db_state gauge")
	fmt.Fprintf(&b, "infoflow_db_state{state=\"%s\"} 1\n", escapePromLabel(dbState))

	fmt.Fprintln(&b, "# HELP infoflow_db_failovers_total Total database failover events.")
	fmt.Fprintln(&b, "# TYPE infoflow_db_failovers_total counter")
	fmt.Fprintf(&b, "infoflow_db_failovers_total %d\n", rs.DBFailovers)

	fmt.Fprintln(&b, "# HELP infoflow_redis_fallback_hits_total Total requests handled via Redis fallback.")
	fmt.Fprintln(&b, "# TYPE infoflow_redis_fallback_hits_total counter")
	fmt.Fprintf(&b, "infoflow_redis_fallback_hits_total %d\n", rs.RedisFallbackHits)

	return b.Bytes()
}
