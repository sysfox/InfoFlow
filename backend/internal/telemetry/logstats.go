package telemetry

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxDistinctMessages = 128
	maxRecentEvents     = 50
)

// LogEvent captures a recent WARN or ERROR log entry.
type LogEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
	ErrAttr   string    `json:"err,omitempty"`
}

// MessageCount represents an aggregated warn/error log message count.
type MessageCount struct {
	Message string `json:"message"`
	Count   int64  `json:"count"`
}

// LogStatsSnapshot is a point-in-time summary of structured log activity.
type LogStatsSnapshot struct {
	Debug        int64          `json:"debug"`
	Info         int64          `json:"info"`
	Warn         int64          `json:"warn"`
	Error        int64          `json:"error"`
	TopErrors    []MessageCount `json:"top_errors"`
	TopWarnings  []MessageCount `json:"top_warnings"`
	RecentEvents []LogEvent     `json:"recent_events"`
}

// LogStats aggregates slog counts and recent warn/error entries in memory.
type LogStats struct {
	debugCount atomic.Int64
	infoCount  atomic.Int64
	warnCount  atomic.Int64
	errorCount atomic.Int64

	mu           sync.Mutex
	errorMsgs    map[string]int64
	warnMsgs     map[string]int64
	recentEvents []LogEvent
}

// NewLogStats constructs a fresh LogStats collector.
func NewLogStats() *LogStats {
	return &LogStats{
		errorMsgs:    make(map[string]int64),
		warnMsgs:     make(map[string]int64),
		recentEvents: make([]LogEvent, 0, maxRecentEvents),
	}
}

func (ls *LogStats) record(level slog.Level, msg, errAttr string, ts time.Time) {
	switch {
	case level >= slog.LevelError:
		ls.errorCount.Add(1)
	case level >= slog.LevelWarn:
		ls.warnCount.Add(1)
	case level >= slog.LevelInfo:
		ls.infoCount.Add(1)
	default:
		ls.debugCount.Add(1)
	}

	if level < slog.LevelWarn {
		return
	}

	ls.mu.Lock()
	defer ls.mu.Unlock()
	if level >= slog.LevelError {
		addBounded(ls.errorMsgs, msg)
	} else {
		addBounded(ls.warnMsgs, msg)
	}
	ev := LogEvent{
		Timestamp: ts.UTC(),
		Level:     level.String(),
		Message:   msg,
		ErrAttr:   errAttr,
	}
	if len(ls.recentEvents) >= maxRecentEvents {
		copy(ls.recentEvents, ls.recentEvents[1:])
		ls.recentEvents[len(ls.recentEvents)-1] = ev
	} else {
		ls.recentEvents = append(ls.recentEvents, ev)
	}
}

func addBounded(m map[string]int64, key string) {
	if key == "" {
		key = "(empty)"
	}
	if _, ok := m[key]; ok {
		m[key]++
		return
	}
	if len(m) < maxDistinctMessages {
		m[key] = 1
		return
	}
	m["(other)"]++
}

func topMessages(m map[string]int64, limit int) []MessageCount {
	out := make([]MessageCount, 0, len(m))
	for msg, cnt := range m {
		out = append(out, MessageCount{Message: msg, Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Message < out[j].Message
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Snapshot returns current log statistics and optionally resets counters for the next window.
func (ls *LogStats) Snapshot(reset bool) LogStatsSnapshot {
	if ls == nil {
		return LogStatsSnapshot{
			TopErrors:    []MessageCount{},
			TopWarnings:  []MessageCount{},
			RecentEvents: []LogEvent{},
		}
	}

	var dbg, inf, wrn, errC int64
	if reset {
		dbg = ls.debugCount.Swap(0)
		inf = ls.infoCount.Swap(0)
		wrn = ls.warnCount.Swap(0)
		errC = ls.errorCount.Swap(0)
	} else {
		dbg = ls.debugCount.Load()
		inf = ls.infoCount.Load()
		wrn = ls.warnCount.Load()
		errC = ls.errorCount.Load()
	}

	ls.mu.Lock()
	topErr := topMessages(ls.errorMsgs, 10)
	topWarn := topMessages(ls.warnMsgs, 10)
	recent := make([]LogEvent, len(ls.recentEvents))
	copy(recent, ls.recentEvents)
	if reset {
		ls.errorMsgs = make(map[string]int64)
		ls.warnMsgs = make(map[string]int64)
		ls.recentEvents = ls.recentEvents[:0]
	}
	ls.mu.Unlock()

	return LogStatsSnapshot{
		Debug:        dbg,
		Info:         inf,
		Warn:         wrn,
		Error:        errC,
		TopErrors:    topErr,
		TopWarnings:  topWarn,
		RecentEvents: recent,
	}
}

// LogStatsHandler wraps any slog.Handler and records every emitted log record in LogStats.
type LogStatsHandler struct {
	stats *LogStats
	next  slog.Handler
}

// NewLogStatsHandler wraps next with statistics collection.
func NewLogStatsHandler(stats *LogStats, next slog.Handler) *LogStatsHandler {
	return &LogStatsHandler{stats: stats, next: next}
}

func (h *LogStatsHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *LogStatsHandler) Handle(ctx context.Context, r slog.Record) error {
	var errAttr string
	if r.Level >= slog.LevelWarn {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" || a.Key == "error" || a.Key == "panic" {
				errAttr = a.Value.String()
				return false
			}
			return true
		})
	}
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	h.stats.record(r.Level, r.Message, errAttr, ts)
	return h.next.Handle(ctx, r)
}

func (h *LogStatsHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &LogStatsHandler{
		stats: h.stats,
		next:  h.next.WithAttrs(attrs),
	}
}

func (h *LogStatsHandler) WithGroup(name string) slog.Handler {
	return &LogStatsHandler{
		stats: h.stats,
		next:  h.next.WithGroup(name),
	}
}

type noopCloser struct{}

func (noopCloser) Close() error { return nil }

// NewMultiHandler creates a JSON slog.Handler writing to stdout (and optionally logFilePath)
// wrapped by LogStatsHandler for periodic statistical reporting.
func NewMultiHandler(level slog.Level, logFilePath string) (*LogStats, slog.Handler, io.Closer, error) {
	stats := NewLogStats()
	writer := io.Writer(os.Stdout)
	closer := io.Closer(noopCloser{})

	if logFilePath != "" {
		abs, err := filepath.Abs(logFilePath)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
			return nil, nil, nil, err
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			return nil, nil, nil, err
		}
		writer = io.MultiWriter(os.Stdout, f)
		closer = f
	}

	base := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: level})
	return stats, NewLogStatsHandler(stats, base), closer, nil
}
