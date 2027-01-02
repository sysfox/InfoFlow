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
	{Name: "slicer_presets"},
	{Name: "slicer_workers"},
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
	{Name: "issue_comments", SelfRefColumn: "parent_id"},
	{Name: "issue_comment_reactions"},
	{Name: "issue_activities"},
	{Name: "issue_watchers"},
	{Name: "issue_relations"},
	{Name: "issue_checklists"},
	{Name: "issue_time_logs"},
	{Name: "cycles"},
	{Name: "cycle_issues"},
	{Name: "cycle_snapshots"},
	{Name: "modules"},
	{Name: "module_issues"},
	{Name: "project_intake_forms"},
	{Name: "issue_intake"},
	{Name: "saved_views"},
	{Name: "initiatives"},
	{Name: "initiative_projects"},
	{Name: "milestones"},
	{Name: "objectives"},
	{Name: "key_results"},
	{Name: "project_updates"},
	{Name: "hill_chart_dots"},
	{Name: "planner_blocks"},
	{Name: "pages", SelfRefColumn: "parent_id"},
	{Name: "page_links"},
	{Name: "page_comments", SelfRefColumn: "parent_id"},
	{Name: "page_reactions"},
	{Name: "page_versions"},
	{Name: "page_templates"},
	{Name: "page_shares"},
	{Name: "whiteboards"},
	{Name: "channels"},
	{Name: "channel_messages", SelfRefColumn: "parent_id"},
	{Name: "message_reactions"},
	{Name: "checkins"},
	{Name: "checkin_responses"},
	{Name: "custom_field_defs"},
	{Name: "custom_field_values"},
	{Name: "automation_rules"},
	{Name: "git_integrations"},
	{Name: "issue_git_links"},
	{Name: "issue_entity_links"},
	{Name: "project_alert_routes"},
	{Name: "notifications"},
	{Name: "attachments"},
	{Name: "node_releases"},
	{Name: "node_auth_codes"},
	{Name: "nodes"},
	{Name: "node_workspace_bindings"},
	{Name: "compute_node_members"},
	{Name: "compute_bundles"},
	{Name: "compute_jobs"},
	{Name: "node_printers"},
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
	TableSpec{Name: "system_logs"},
	TableSpec{Name: "report_schedule_settings"},
	TableSpec{Name: "agent_ota_settings"},
	TableSpec{Name: "storage_settings"},
	TableSpec{Name: "ai_settings"},
	TableSpec{Name: "automation_logs"},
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

// ResetTableSequences advances every SERIAL/BIGSERIAL/IDENTITY sequence owned by
// public.<tableName> so subsequent inserts after explicit-ID loads (sync or restore)
// cannot collide with existing primary keys.
func ResetTableSequences(ctx context.Context, q Querier, tableName string) error {
	rows, err := q.Query(ctx, `
		SELECT a.attname, pg_get_serial_sequence(format('%I.%I', n.nspname, c.relname), a.attname)
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relname = $1
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		  AND pg_get_serial_sequence(format('%I.%I', n.nspname, c.relname), a.attname) IS NOT NULL
		ORDER BY a.attnum ASC
	`, tableName)
	if err != nil {
		return fmt.Errorf("lookup owned sequences for %s: %w", tableName, err)
	}

	type seqCol struct {
		col string
		seq string
	}
	var owned []seqCol
	for rows.Next() {
		var sc seqCol
		if err := rows.Scan(&sc.col, &sc.seq); err != nil {
			rows.Close()
			return fmt.Errorf("scan sequence metadata for %s: %w", tableName, err)
		}
		if sc.seq != "" {
			owned = append(owned, sc)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate sequence metadata for %s: %w", tableName, err)
	}
	rows.Close()

	tblIdent := QuoteIdent(tableName)
	for _, sc := range owned {
		colIdent := QuoteIdent(sc.col)
		stmt := fmt.Sprintf(
			"SELECT setval($1, COALESCE(MAX(%s), 1), MAX(%s) IS NOT NULL) FROM %s",
			colIdent, colIdent, tblIdent,
		)
		var ignored int64
		if err := q.QueryRow(ctx, stmt, sc.seq).Scan(&ignored); err != nil {
			return fmt.Errorf("reset sequence %s for %s.%s: %w", sc.seq, tableName, sc.col, err)
		}
	}
	return nil
}
