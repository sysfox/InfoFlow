package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// TableSpec describes a database table in FK-safe topological order.
// SelfRefColumn specifies a nullable self-referencing foreign key (e.g. parent_id)
// that must be inserted in a second pass during logical sync or backup restore.
type TableSpec struct {
	Name          string
	SelfRefColumn string
}

// Querier is the minimal query surface shared by *pgxpool.Pool, *pgxpool.Conn, pgx.Tx, and *Manager.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// BusinessTables lists core InfoFlow domain tables in foreign-key-safe parent-before-child order.
// Operational tables (backup_records, system_reports) are intentionally excluded so restoring a
// business snapshot does not destroy recent operational history.
var BusinessTables = []TableSpec{
	{Name: "users"},
	{Name: "workspaces"},
	{Name: "workspace_members"},
	{Name: "workspace_invites"},
	{Name: "api_tokens"},
	{Name: "user_sessions"},
	{Name: "projects"},
	{Name: "project_members"},
	{Name: "states"},
	{Name: "labels"},
	{Name: "issues", SelfRefColumn: "parent_id"},
	{Name: "issue_labels"},
	{Name: "issue_comments"},
	{Name: "issue_activities"},
	{Name: "cycles"},
	{Name: "cycle_issues"},
	{Name: "modules"},
	{Name: "module_issues"},
	{Name: "pages", SelfRefColumn: "parent_id"},
	{Name: "attachments"},
	{Name: "node_releases"},
	{Name: "node_auth_codes"},
	{Name: "nodes"},
	{Name: "node_tasks"},
	{Name: "node_task_runs"},
	{Name: "node_monitors"},
	{Name: "node_alert_rules"},
	{Name: "node_alert_events"},
	{Name: "node_audit_logs"},
}

// ApplicationTables lists every application table including operational telemetry/backup tables.
var ApplicationTables = append(
	append([]TableSpec(nil), BusinessTables...),
	TableSpec{Name: "node_metrics"},
	TableSpec{Name: "node_monitor_results"},
	TableSpec{Name: "backup_records"},
	TableSpec{Name: "system_reports"},
)

// QuoteIdent quotes a PostgreSQL identifier safely.
func QuoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

// TableExists reports whether public.<tableName> currently exists.
func TableExists(ctx context.Context, q Querier, tableName string) (bool, error) {
	var reg *string
	if err := q.QueryRow(ctx, "SELECT to_regclass($1)", "public."+tableName).Scan(&reg); err != nil {
		return false, err
	}
	return reg != nil, nil
}

// TableColumns returns all non-generated column names of public.<tableName> in ordinal order.
func TableColumns(ctx context.Context, q Querier, tableName string) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT column_name
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name = $1
		  AND is_generated = 'NEVER'
		ORDER BY ordinal_position ASC
	`, tableName)
	if err != nil {
		return nil, fmt.Errorf("query columns for %s: %w", tableName, err)
	}
	defer rows.Close()

	var cols []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan column for %s: %w", tableName, err)
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}
