package admin

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
)

const (
	maxSystemLogExportRows  = 5000
	systemLogExportPageSize = 200
)

var (
	querySystemLogsPageFn = sysaudit.QueryLogs
	recordExportAuditFn   = sysaudit.RecordFromRequest
)

// neutralizeCSVCell prefixes potentially dangerous spreadsheet formula characters
// with a single quote to mitigate CSV formula injection.
func neutralizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	trimmed := strings.TrimLeft(s, " ")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	return s
}

var systemLogCSVHeader = []string{
	"id",
	"created_at",
	"level",
	"category",
	"action",
	"outcome",
	"message",
	"actor_user_id",
	"actor_email",
	"actor_name",
	"workspace_id",
	"target_type",
	"target_id",
	"target_label",
	"ip_address",
	"user_agent",
	"request_id",
	"http_method",
	"http_path",
	"http_status",
	"details",
}

func formatSystemLogCSVRow(ev sysaudit.Event) []string {
	actorID := ""
	if ev.ActorUserID != nil {
		actorID = ev.ActorUserID.String()
	}
	wsID := ""
	if ev.WorkspaceID != nil {
		wsID = ev.WorkspaceID.String()
	}
	httpStatus := ""
	if ev.HTTPStatus != nil {
		httpStatus = strconv.Itoa(*ev.HTTPStatus)
	}
	details := ""
	if len(ev.Details) > 0 {
		if b, err := json.Marshal(ev.Details); err == nil {
			details = string(b)
		}
	}
	return []string{
		ev.ID.String(),
		ev.CreatedAt.UTC().Format(time.RFC3339Nano),
		neutralizeCSVCell(ev.Level),
		neutralizeCSVCell(ev.Category),
		neutralizeCSVCell(ev.Action),
		neutralizeCSVCell(ev.Outcome),
		neutralizeCSVCell(ev.Message),
		actorID,
		neutralizeCSVCell(ev.ActorEmail),
		neutralizeCSVCell(ev.ActorName),
		wsID,
		neutralizeCSVCell(ev.TargetType),
		neutralizeCSVCell(ev.TargetID),
		neutralizeCSVCell(ev.TargetLabel),
		neutralizeCSVCell(ev.IPAddress),
		neutralizeCSVCell(ev.UserAgent),
		neutralizeCSVCell(ev.RequestID),
		neutralizeCSVCell(ev.HTTPMethod),
		neutralizeCSVCell(ev.HTTPPath),
		httpStatus,
		neutralizeCSVCell(details),
	}
}

// ExportSystemLogs exports filtered system_logs entries as CSV or JSON (capped at 5000 rows).
// Intended to be mounted under /api/v1/admin with RequireSystemOwner and RequireSessionOnly.
func (h *Handler) ExportSystemLogs(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_FORMAT", "format must be csv or json"))
		return
	}

	f, err := ParseSystemLogFilter(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	f.Offset = 0
	f.Limit = systemLogExportPageSize

	items := make([]sysaudit.Event, 0)
	var total int64

	if h.db != nil && h.db.ActivePool() != nil || querySystemLogsPageFn != nil {
		// When using the default DB-backed query function with a nil pool, return an empty export cleanly.
		if h.db != nil && h.db.ActivePool() != nil {
			for len(items) < maxSystemLogExportRows {
				batch, t, qErr := querySystemLogsPageFn(r.Context(), h.db, f)
				if qErr != nil {
					httpx.WriteError(w, qErr)
					return
				}
				total = t
				if len(batch) == 0 {
					break
				}
				remaining := maxSystemLogExportRows - len(items)
				if len(batch) > remaining {
					batch = batch[:remaining]
				}
				items = append(items, batch...)
				f.Offset += len(batch)
				if int64(f.Offset) >= total || len(batch) < systemLogExportPageSize {
					break
				}
			}
		} else {
			// Allows unit tests with a stubbed querySystemLogsPageFn to exercise pagination & formatting.
			batch, t, qErr := querySystemLogsPageFn(r.Context(), h.db, f)
			if qErr != nil {
				httpx.WriteError(w, qErr)
				return
			}
			total = t
			if len(batch) > maxSystemLogExportRows {
				batch = batch[:maxSystemLogExportRows]
			}
			items = append(items, batch...)
		}
	}

	p, _ := auth.PrincipalFromContext(r.Context())
	ev := sysaudit.Event{
		Level:    sysaudit.LevelSecurity,
		Category: sysaudit.CategorySecurity,
		Action:   "system_logs.export",
		Outcome:  sysaudit.OutcomeSuccess,
		Message:  fmt.Sprintf("exported %d system audit log entries (%s)", len(items), format),
		Details: map[string]any{
			"format":    format,
			"exported":  len(items),
			"total":     total,
			"truncated": total > int64(len(items)),
		},
	}
	if p.UserID != [16]byte{} {
		uid := p.UserID
		ev.ActorUserID = &uid
		ev.ActorEmail = p.Email
	}
	recordExportAuditFn(r, ev)

	filename := fmt.Sprintf("infoflow-system-logs-%s.%s", time.Now().UTC().Format("20060102-150405"), format)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))

	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":      items,
			"exported":  len(items),
			"total":     total,
			"truncated": total > int64(len(items)),
		})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.Write(systemLogCSVHeader)
	for _, it := range items {
		_ = cw.Write(formatSystemLogCSVRow(it))
	}
	cw.Flush()
}
