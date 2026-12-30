package sysaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
)

// Filter holds query parameters for listing and filtering system_logs.
type Filter struct {
	Level       string
	Category    string
	Action      string
	Outcome     string
	Actor       string
	ActorUserID *uuid.UUID
	WorkspaceID *uuid.UUID
	TargetType  string
	TargetID    string
	Target      string
	IP          string
	RequestID   string
	Query       string
	From        *time.Time
	To          *time.Time
	SortBy      string
	SortOrder   string
	Limit       int
	Offset      int
}

// CountItem represents a facet bucket count.
type CountItem struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// Summary provides aggregated counts for quick filter pills and KPI cards.
type Summary struct {
	Total       int64       `json:"total"`
	ByLevel     []CountItem `json:"by_level"`
	ByCategory  []CountItem `json:"by_category"`
	ByOutcome   []CountItem `json:"by_outcome"`
	WindowHours int         `json:"window_hours"`
}

func EscapeILIKE(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

var allowedSortColumns = map[string]string{
	"created_at": "created_at",
	"level":      "level",
	"category":   "category",
	"action":     "action",
	"outcome":    "outcome",
	"status":     "http_status",
}

// ResolveOrderBy validates sort column and direction against a strict allowlist.
func ResolveOrderBy(sortBy, sortOrder string) string {
	col, ok := allowedSortColumns[strings.ToLower(strings.TrimSpace(sortBy))]
	if !ok {
		col = "created_at"
	}
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "asc") {
		dir = "ASC"
	}
	return fmt.Sprintf("%s %s, id %s", col, dir, dir)
}

// BuildWhereClause constructs a parameterized SQL WHERE clause from Filter.
func BuildWhereClause(f Filter) (string, []any) {
	clauses := make([]string, 0, 12)
	args := make([]any, 0, 16)

	add := func(cond string, val any) {
		args = append(args, val)
		clauses = append(clauses, fmt.Sprintf(cond, len(args)))
	}

	if v := strings.ToLower(strings.TrimSpace(f.Level)); v != "" {
		add("level = $%d", v)
	}
	if v := strings.ToLower(strings.TrimSpace(f.Category)); v != "" {
		add("category = $%d", v)
	}
	if v := strings.TrimSpace(f.Action); v != "" {
		add("action ILIKE '%%' || $%d || '%%' ESCAPE '\\'", EscapeILIKE(v))
	}
	if v := strings.ToLower(strings.TrimSpace(f.Outcome)); v != "" {
		add("outcome = $%d", v)
	}
	if f.ActorUserID != nil {
		add("actor_user_id = $%d", *f.ActorUserID)
	}
	if v := strings.TrimSpace(f.Actor); v != "" {
		esc := EscapeILIKE(v)
		args = append(args, esc)
		idx := len(args)
		clauses = append(clauses, fmt.Sprintf("(actor_email ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR actor_name ILIKE '%%' || $%d || '%%' ESCAPE '\\')", idx, idx))
	}
	if f.WorkspaceID != nil {
		add("workspace_id = $%d", *f.WorkspaceID)
	}
	if v := strings.TrimSpace(f.TargetType); v != "" {
		add("target_type = $%d", v)
	}
	if v := strings.TrimSpace(f.TargetID); v != "" {
		add("target_id = $%d", v)
	}
	if v := strings.TrimSpace(f.Target); v != "" {
		esc := EscapeILIKE(v)
		args = append(args, esc)
		idx := len(args)
		clauses = append(clauses, fmt.Sprintf("(target_label ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR target_id ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR target_type ILIKE '%%' || $%d || '%%' ESCAPE '\\')", idx, idx, idx))
	}
	if v := strings.TrimSpace(f.IP); v != "" {
		add("ip_address ILIKE '%%' || $%d || '%%' ESCAPE '\\'", EscapeILIKE(v))
	}
	if v := strings.TrimSpace(f.RequestID); v != "" {
		add("request_id = $%d", v)
	}
	if f.From != nil {
		add("created_at >= $%d", f.From.UTC())
	}
	if f.To != nil {
		add("created_at <= $%d", f.To.UTC())
	}
	if v := strings.TrimSpace(f.Query); v != "" {
		esc := EscapeILIKE(v)
		args = append(args, esc)
		idx := len(args)
		clauses = append(clauses, fmt.Sprintf(
			"(action ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR message ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR actor_email ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR actor_name ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR target_label ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR target_id ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR http_path ILIKE '%%' || $%d || '%%' ESCAPE '\\' OR request_id ILIKE '%%' || $%d || '%%' ESCAPE '\\')",
			idx, idx, idx, idx, idx, idx, idx, idx,
		))
	}

	if len(clauses) == 0 {
		return "TRUE", args
	}
	return strings.Join(clauses, " AND "), args
}

// QueryLogs returns paginated system_logs matching f along with the total count.
func QueryLogs(ctx context.Context, dbMgr *db.Manager, f Filter) ([]Event, int64, error) {
	if dbMgr == nil || dbMgr.ActivePool() == nil {
		return []Event{}, 0, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	whereSQL, args := BuildWhereClause(f)
	countSQL := "SELECT COUNT(*) FROM system_logs WHERE " + whereSQL
	var total int64
	if err := dbMgr.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	orderBy := ResolveOrderBy(f.SortBy, f.SortOrder)
	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	listArgs := append(append([]any(nil), args...), limit, offset)

	listSQL := fmt.Sprintf(`
		SELECT id, level, category, action, outcome, message,
		       actor_user_id, actor_email, actor_name, workspace_id,
		       target_type, target_id, target_label,
		       ip_address, user_agent, request_id, http_method, http_path, http_status,
		       details, created_at
		FROM system_logs
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, whereSQL, orderBy, limitIdx, offsetIdx)

	rows, err := dbMgr.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]Event, 0, min(limit, 64))
	for rows.Next() {
		var ev Event
		var rawDetails []byte
		if err := rows.Scan(
			&ev.ID, &ev.Level, &ev.Category, &ev.Action, &ev.Outcome, &ev.Message,
			&ev.ActorUserID, &ev.ActorEmail, &ev.ActorName, &ev.WorkspaceID,
			&ev.TargetType, &ev.TargetID, &ev.TargetLabel,
			&ev.IPAddress, &ev.UserAgent, &ev.RequestID, &ev.HTTPMethod, &ev.HTTPPath, &ev.HTTPStatus,
			&rawDetails, &ev.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		if len(rawDetails) > 0 {
			_ = json.Unmarshal(rawDetails, &ev.Details)
		}
		if ev.Details == nil {
			ev.Details = map[string]any{}
		}
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// GetLog fetches a single system_logs entry by UUID.
func GetLog(ctx context.Context, dbMgr *db.Manager, logID uuid.UUID) (*Event, error) {
	var ev Event
	var rawDetails []byte
	err := dbMgr.QueryRow(ctx, `
		SELECT id, level, category, action, outcome, message,
		       actor_user_id, actor_email, actor_name, workspace_id,
		       target_type, target_id, target_label,
		       ip_address, user_agent, request_id, http_method, http_path, http_status,
		       details, created_at
		FROM system_logs
		WHERE id = $1
	`, logID).Scan(
		&ev.ID, &ev.Level, &ev.Category, &ev.Action, &ev.Outcome, &ev.Message,
		&ev.ActorUserID, &ev.ActorEmail, &ev.ActorName, &ev.WorkspaceID,
		&ev.TargetType, &ev.TargetID, &ev.TargetLabel,
		&ev.IPAddress, &ev.UserAgent, &ev.RequestID, &ev.HTTPMethod, &ev.HTTPPath, &ev.HTTPStatus,
		&rawDetails, &ev.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(rawDetails) > 0 {
		_ = json.Unmarshal(rawDetails, &ev.Details)
	}
	if ev.Details == nil {
		ev.Details = map[string]any{}
	}
	return &ev, nil
}

// GetSummary returns aggregated facet counts for the recent windowHours window.
func GetSummary(ctx context.Context, dbMgr *db.Manager, windowHours int) (*Summary, error) {
	if windowHours <= 0 {
		windowHours = 24
	}
	if windowHours > 24*90 {
		windowHours = 24 * 90
	}
	sum := &Summary{
		WindowHours: windowHours,
		ByLevel:     []CountItem{},
		ByCategory:  []CountItem{},
		ByOutcome:   []CountItem{},
	}
	if dbMgr == nil || dbMgr.ActivePool() == nil {
		return sum, nil
	}
	since := time.Now().UTC().Add(-time.Duration(windowHours) * time.Hour)

	if err := dbMgr.QueryRow(ctx, "SELECT COUNT(*) FROM system_logs WHERE created_at >= $1", since).Scan(&sum.Total); err != nil {
		return nil, err
	}

	queryFacet := func(col string) ([]CountItem, error) {
		rows, err := dbMgr.Query(ctx, fmt.Sprintf(`
			SELECT %s, COUNT(*) AS cnt
			FROM system_logs
			WHERE created_at >= $1
			GROUP BY %s
			ORDER BY cnt DESC, %s ASC
			LIMIT 20
		`, col, col, col), since)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []CountItem{}
		for rows.Next() {
			var it CountItem
			if err := rows.Scan(&it.Key, &it.Count); err != nil {
				return nil, err
			}
			out = append(out, it)
		}
		return out, rows.Err()
	}

	var err error
	if sum.ByLevel, err = queryFacet("level"); err != nil {
		return nil, err
	}
	if sum.ByCategory, err = queryFacet("category"); err != nil {
		return nil, err
	}
	if sum.ByOutcome, err = queryFacet("outcome"); err != nil {
		return nil, err
	}
	return sum, nil
}
