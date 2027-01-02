package telemetry

import (
	"bufio"
	"errors"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	maxLatencySamples = 4096
	maxRoutesTracked  = 256
)

// RouteMetric captures aggregated stats for one HTTP route pattern.
type RouteMetric struct {
	Route      string  `json:"route"`
	Count      int64   `json:"count"`
	Errors     int64   `json:"errors"`
	SlowCount  int64   `json:"slow_count"`
	AvgMS      float64 `json:"avg_ms"`
	MaxMS      float64 `json:"max_ms"`
	totalDurMS float64
}

// HTTPMetricsSnapshot summarizes HTTP traffic and latency for a window.
type HTTPMetricsSnapshot struct {
	TotalRequests  int64         `json:"total_requests"`
	Status2xx      int64         `json:"status_2xx"`
	Status3xx      int64         `json:"status_3xx"`
	Status4xx      int64         `json:"status_4xx"`
	Status5xx      int64         `json:"status_5xx"`
	AuthErrors     int64         `json:"auth_errors"`
	RateLimited    int64         `json:"rate_limited"`
	SlowRequests   int64         `json:"slow_requests"`
	SlowThreshMS   int64         `json:"slow_threshold_ms"`
	ErrorRatePct   float64       `json:"error_rate_pct"`
	LatencyP50MS   float64       `json:"latency_p50_ms"`
	LatencyP95MS   float64       `json:"latency_p95_ms"`
	LatencyP99MS   float64       `json:"latency_p99_ms"`
	TopRoutes      []RouteMetric `json:"top_routes"`
	SlowestRoutes  []RouteMetric `json:"slowest_routes"`
	ErrorRoutes    []RouteMetric `json:"error_routes"`
}

// HTTPCollector records per-route HTTP request counts, status buckets, and latency percentiles.
type HTTPCollector struct {
	slowThreshold time.Duration

	mu           sync.Mutex
	total        int64
	s2xx         int64
	s3xx         int64
	s4xx         int64
	s5xx         int64
	authErrors   int64
	rateLimited  int64
	slowRequests int64
	samples      []float64
	sampleIdx    int64
	routes       map[string]*RouteMetric
}

// NewHTTPCollector constructs an HTTPCollector with the given slow request threshold.
func NewHTTPCollector(slowThreshold time.Duration) *HTTPCollector {
	if slowThreshold <= 0 {
		slowThreshold = 500 * time.Millisecond
	}
	return &HTTPCollector{
		slowThreshold: slowThreshold,
		samples:       make([]float64, 0, maxLatencySamples),
		routes:        make(map[string]*RouteMetric),
	}
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *metricsResponseWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *metricsResponseWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *metricsResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *metricsResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("http.Hijacker not supported")
	}
	return hj.Hijack()
}

// Middleware records HTTP metrics for every request, skipping /healthz noise
// and long-lived Server-Sent Events (SSE) streams so they do not skew latency percentiles.
func (c *HTTPCollector) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		mw := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(mw, r)
		if r.URL.Path == "/healthz" {
			return
		}
		if strings.Contains(strings.ToLower(mw.Header().Get("Content-Type")), "text/event-stream") {
			return
		}
		route := "unmatched"
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			if pat := rctx.RoutePattern(); pat != "" {
				route = r.Method + " " + pat
			}
		}
		c.Record(route, mw.status, time.Since(start))
	})
}

// Record stores one completed HTTP request measurement.
func (c *HTTPCollector) Record(route string, status int, dur time.Duration) {
	ms := float64(dur.Microseconds()) / 1000.0
	isSlow := dur >= c.slowThreshold
	isErr := status >= 400

	c.mu.Lock()
	defer c.mu.Unlock()

	c.total++
	switch {
	case status >= 500:
		c.s5xx++
	case status >= 400:
		c.s4xx++
	case status >= 300:
		c.s3xx++
	default:
		c.s2xx++
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		c.authErrors++
	}
	if status == http.StatusTooManyRequests {
		c.rateLimited++
	}
	if isSlow {
		c.slowRequests++
	}

	// Bounded ring reservoir for latency percentiles.
	if len(c.samples) < maxLatencySamples {
		c.samples = append(c.samples, ms)
	} else {
		c.samples[c.sampleIdx%maxLatencySamples] = ms
	}
	c.sampleIdx++

	rm, ok := c.routes[route]
	if !ok {
		if len(c.routes) >= maxRoutesTracked {
			route = "(other)"
			rm = c.routes[route]
		}
		if rm == nil {
			rm = &RouteMetric{Route: route}
			c.routes[route] = rm
		}
	}
	rm.Count++
	rm.totalDurMS += ms
	if ms > rm.MaxMS {
		rm.MaxMS = ms
	}
	if isErr {
		rm.Errors++
	}
	if isSlow {
		rm.SlowCount++
	}
}

// Snapshot computes current HTTP metrics and optionally resets counters for the next window.
func (c *HTTPCollector) Snapshot(reset bool) HTTPMetricsSnapshot {
	if c == nil {
		return HTTPMetricsSnapshot{
			TopRoutes:     []RouteMetric{},
			SlowestRoutes: []RouteMetric{},
			ErrorRoutes:   []RouteMetric{},
		}
	}

	c.mu.Lock()
	snap := HTTPMetricsSnapshot{
		TotalRequests: c.total,
		Status2xx:     c.s2xx,
		Status3xx:     c.s3xx,
		Status4xx:     c.s4xx,
		Status5xx:     c.s5xx,
		AuthErrors:    c.authErrors,
		RateLimited:   c.rateLimited,
		SlowRequests:  c.slowRequests,
		SlowThreshMS:  c.slowThreshold.Milliseconds(),
	}
	if snap.TotalRequests > 0 {
		snap.ErrorRatePct = round2(float64(snap.Status5xx) * 100.0 / float64(snap.TotalRequests))
	}

	samplesCopy := make([]float64, len(c.samples))
	copy(samplesCopy, c.samples)

	allRoutes := make([]RouteMetric, 0, len(c.routes))
	for _, rm := range c.routes {
		cp := *rm
		if cp.Count > 0 {
			cp.AvgMS = round2(cp.totalDurMS / float64(cp.Count))
		}
		cp.MaxMS = round2(cp.MaxMS)
		allRoutes = append(allRoutes, cp)
	}

	if reset {
		c.total = 0
		c.s2xx = 0
		c.s3xx = 0
		c.s4xx = 0
		c.s5xx = 0
		c.authErrors = 0
		c.rateLimited = 0
		c.slowRequests = 0
		c.samples = c.samples[:0]
		c.sampleIdx = 0
		c.routes = make(map[string]*RouteMetric)
	}
	c.mu.Unlock()

	if len(samplesCopy) > 0 {
		sort.Float64s(samplesCopy)
		snap.LatencyP50MS = round2(percentile(samplesCopy, 0.50))
		snap.LatencyP95MS = round2(percentile(samplesCopy, 0.95))
		snap.LatencyP99MS = round2(percentile(samplesCopy, 0.99))
	}

	snap.TopRoutes = topRoutes(allRoutes, func(a, b RouteMetric) bool { return a.Count > b.Count }, 10)
	snap.SlowestRoutes = topRoutes(allRoutes, func(a, b RouteMetric) bool { return a.MaxMS > b.MaxMS }, 10)

	errRoutes := make([]RouteMetric, 0)
	for _, rm := range allRoutes {
		if rm.Errors > 0 {
			errRoutes = append(errRoutes, rm)
		}
	}
	snap.ErrorRoutes = topRoutes(errRoutes, func(a, b RouteMetric) bool { return a.Errors > b.Errors }, 10)
	return snap
}

func topRoutes(in []RouteMetric, less func(a, b RouteMetric) bool, limit int) []RouteMetric {
	out := make([]RouteMetric, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool {
		return less(out[i], out[j])
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
