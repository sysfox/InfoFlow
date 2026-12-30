package admin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
)

func parseTimeQuery(raw string) (*time.Time, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		u := t.UTC()
		return &u, nil
	}
	return nil, httpx.BadRequest("INVALID_TIME", "invalid timestamp format (expected RFC3339 or YYYY-MM-DD)")
}

func parseOptionalUUIDQuery(raw, field string) (*uuid.UUID, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil, nil
	}
	parsed, err := id.Parse(v)
	if err != nil {
		return nil, httpx.BadRequest("INVALID_ID", "invalid "+field+" identifier")
	}
	return &parsed, nil
}

// ParseSystemLogFilter parses and validates query parameters for /api/v1/admin/logs.
func ParseSystemLogFilter(r *http.Request) (sysaudit.Filter, error) {
	q := r.URL.Query()
	limit, offset := httpx.ParsePagination(r, 50, 200)

	from, err := parseTimeQuery(q.Get("from"))
	if err != nil {
		return sysaudit.Filter{}, err
	}
	to, err := parseTimeQuery(q.Get("to"))
	if err != nil {
		return sysaudit.Filter{}, err
	}
	if from != nil && to != nil && from.After(*to) {
		return sysaudit.Filter{}, httpx.BadRequest("INVALID_TIME_RANGE", "'from' must be before or equal to 'to'")
	}

	actorUserID, err := parseOptionalUUIDQuery(q.Get("actor_user_id"), "actor_user_id")
	if err != nil {
		return sysaudit.Filter{}, err
	}
	wsID, err := parseOptionalUUIDQuery(q.Get("workspace_id"), "workspace_id")
	if err != nil {
		return sysaudit.Filter{}, err
	}

	level := strings.ToLower(strings.TrimSpace(q.Get("level")))
	if level != "" {
		switch level {
		case sysaudit.LevelDebug, sysaudit.LevelInfo, sysaudit.LevelWarn, sysaudit.LevelError, sysaudit.LevelSecurity:
		default:
			return sysaudit.Filter{}, httpx.BadRequest("INVALID_LEVEL", "level must be debug, info, warn, error, or security")
		}
	}

	outcome := strings.ToLower(strings.TrimSpace(q.Get("outcome")))
	if outcome != "" {
		switch outcome {
		case sysaudit.OutcomeSuccess, sysaudit.OutcomeFailure, sysaudit.OutcomeDenied:
		default:
			return sysaudit.Filter{}, httpx.BadRequest("INVALID_OUTCOME", "outcome must be success, failure, or denied")
		}
	}

	return sysaudit.Filter{
		Level:       level,
		Category:    strings.ToLower(strings.TrimSpace(q.Get("category"))),
		Action:      strings.TrimSpace(q.Get("action")),
		Outcome:     outcome,
		Actor:       strings.TrimSpace(q.Get("actor")),
		ActorUserID: actorUserID,
		WorkspaceID: wsID,
		TargetType:  strings.TrimSpace(q.Get("target_type")),
		TargetID:    strings.TrimSpace(q.Get("target_id")),
		Target:      strings.TrimSpace(q.Get("target")),
		IP:          strings.TrimSpace(q.Get("ip")),
		RequestID:   strings.TrimSpace(q.Get("request_id")),
		Query:       strings.TrimSpace(q.Get("q")),
		From:        from,
		To:          to,
		SortBy:      strings.TrimSpace(q.Get("sort")),
		SortOrder:   strings.TrimSpace(q.Get("order")),
		Limit:       limit,
		Offset:      offset,
	}, nil
}

// ListSystemLogs returns paginated and filtered system_logs rows (is_system_admin + session only).
func (h *Handler) ListSystemLogs(w http.ResponseWriter, r *http.Request) {
	f, err := ParseSystemLogFilter(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.db == nil || h.db.ActivePool() == nil {
		httpx.WriteList(w, http.StatusOK, []sysaudit.Event{}, 0, f.Limit, f.Offset)
		return
	}
	items, total, err := sysaudit.QueryLogs(r.Context(), h.db, f)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, f.Limit, f.Offset)
}

// GetSystemLog returns a single system_logs entry by UUID.
func (h *Handler) GetSystemLog(w http.ResponseWriter, r *http.Request) {
	logID, err := httpx.ParseUUIDParam(r, "logId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.db == nil || h.db.ActivePool() == nil {
		httpx.WriteError(w, httpx.NotFound("system log not found"))
		return
	}
	ev, err := sysaudit.GetLog(r.Context(), h.db, logID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("system log not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, ev)
}

// GetSystemLogsSummary returns recent facet counts by level, category, and outcome.
func (h *Handler) GetSystemLogsSummary(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if raw := strings.TrimSpace(r.URL.Query().Get("hours")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 24*90 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_HOURS", "hours must be between 1 and 2160"))
			return
		}
		hours = n
	}
	sum, err := sysaudit.GetSummary(r.Context(), h.db, hours)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}
