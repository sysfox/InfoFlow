package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MigrateAll applies pending migrations to the primary node and (when configured,
// reachable, and writable) to the secondary node as well.
func MigrateAll(ctx context.Context, mgr *Manager) error {
	if mgr == nil {
		return errors.New("database manager is nil")
	}

	st := mgr.Status()
	activePool := mgr.ActivePool()
	if activePool == nil {
		return errors.New("no active database pool available for migration")
	}

	if st.ActiveNode == RolePrimary || !st.Secondary.InRecovery {
		if err := Migrate(ctx, activePool); err != nil {
			return fmt.Errorf("migrate active node (%s): %w", st.ActiveNode, err)
		}
	} else {
		slog.Warn("active database is in recovery; skipping migrations")
	}

	// Keep writable secondary schema aligned when available.
	if st.ActiveNode == RolePrimary && st.Secondary.Configured && st.Secondary.Healthy && !st.Secondary.InRecovery {
		if secPool := mgr.SecondaryPool(); secPool != nil {
			if err := Migrate(ctx, secPool); err != nil {
				slog.Warn("failed to apply migrations to secondary database", "err", err)
			}
		}
	}
	return nil
}

// StartStandbySyncLoop periodically copies a consistent logical snapshot from the active node
// to the writable standby node when configured with ModeStandbySync.
func (m *Manager) StartStandbySyncLoop(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.RLock()
	secConfigured := m.secondary != nil && m.secondary.configured
	mode := m.cfg.Mode
	interval := m.cfg.SyncInterval
	m.mu.RUnlock()
	if !secConfigured || mode != ModeStandbySync || interval <= 0 {
		return
	}
	slog.Info("starting standby logical sync loop", "interval", interval.String())
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			report, err := m.SyncStandby(ctx)
			if err != nil {
				slog.Warn("scheduled standby sync failed", "err", err)
			} else {
				slog.Info("scheduled standby sync completed",
					"source", report.Source, "target", report.Target,
					"tables", report.TablesSynced, "rows", report.TotalRows,
					"duration_ms", report.DurationMS)
			}
		}
	}
}

const syncBatchSize = 500

type selfRefUpdate struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
}

func joinJSONArray(items []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(item)
	}
	b.WriteByte(']')
	return b.String()
}

type tableSnapshot struct {
	spec    TableSpec
	columns []string
	rows    []string
}

// SyncStandby performs a consistent logical snapshot copy from the active database node
// to the inactive writable standby node inside a single target transaction.
func (m *Manager) SyncStandby(ctx context.Context) (*SyncReport, error) {
	if m == nil {
		return nil, errors.New("database manager is nil")
	}
	if !m.syncMu.TryLock() {
		return nil, errors.New("another standby sync is already in progress")
	}
	defer m.syncMu.Unlock()

	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return nil, errors.New("database manager is closed")
	}
	sourceRole := m.active
	targetRole := m.peerRole(sourceRole)
	sourceNode := m.nodeByRoleLocked(sourceRole)
	targetNode := m.nodeByRoleLocked(targetRole)
	sourcePool := sourceNode.pool
	targetPool := targetNode.pool
	targetConfigured := targetNode.configured
	m.mu.RUnlock()

	report := &SyncReport{
		StartedAt: m.nowFn().UTC(),
		Source:    sourceRole,
		Target:    targetRole,
	}

	fail := func(err error) (*SyncReport, error) {
		report.CompletedAt = m.nowFn().UTC()
		report.DurationMS = report.CompletedAt.Sub(report.StartedAt).Milliseconds()
		report.Error = err.Error()
		m.mu.Lock()
		cp := *report
		m.lastSync = &cp
		m.mu.Unlock()
		return report, err
	}

	if !targetConfigured {
		return fail(fmt.Errorf("target node %s is not configured", targetRole))
	}
	if sourcePool == nil || targetPool == nil {
		return fail(errors.New("both primary and secondary database pools must be connected to sync"))
	}

	var targetInRecovery bool
	if err := targetPool.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&targetInRecovery); err != nil {
		return fail(fmt.Errorf("probe target node %s: %w", targetRole, err))
	}
	if targetInRecovery {
		return fail(fmt.Errorf("target node %s is in recovery (streaming replica); logical sync skipped", targetRole))
	}

	// Ensure target schema is up to date before loading rows.
	if err := Migrate(ctx, targetPool); err != nil {
		return fail(fmt.Errorf("migrate target node %s: %w", targetRole, err))
	}

	// 1. Read consistent snapshot from source inside REPEATABLE READ READ ONLY tx.
	srcTx, err := sourcePool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return fail(fmt.Errorf("begin source snapshot tx: %w", err))
	}
	defer func() { _ = srcTx.Rollback(ctx) }()

	var snapshots []tableSnapshot
	for _, spec := range ApplicationTables {
		exists, err := TableExists(ctx, srcTx, spec.Name)
		if err != nil {
			return fail(fmt.Errorf("check source table %s: %w", spec.Name, err))
		}
		if !exists {
			continue
		}
		cols, err := TableColumns(ctx, srcTx, spec.Name)
		if err != nil {
			return fail(fmt.Errorf("inspect source columns for %s: %w", spec.Name, err))
		}
		if len(cols) == 0 {
			continue
		}
		quotedCols := make([]string, len(cols))
		for i, c := range cols {
			quotedCols[i] = QuoteIdent(c)
		}
		query := fmt.Sprintf("SELECT row_to_json(t)::text FROM (SELECT %s FROM %s) t",
			strings.Join(quotedCols, ", "), QuoteIdent(spec.Name))
		rows, err := srcTx.Query(ctx, query)
		if err != nil {
			return fail(fmt.Errorf("export table %s: %w", spec.Name, err))
		}
		var rawRows []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				return fail(fmt.Errorf("scan row from %s: %w", spec.Name, err))
			}
			rawRows = append(rawRows, line)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fail(fmt.Errorf("iterate rows from %s: %w", spec.Name, err))
		}
		rows.Close()
		snapshots = append(snapshots, tableSnapshot{spec: spec, columns: cols, rows: rawRows})
	}
	_ = srcTx.Commit(ctx)

	// 2. Replace target tables inside a single transaction (FK-safe order with 2-pass self-refs).
	dstTx, err := targetPool.Begin(ctx)
	if err != nil {
		return fail(fmt.Errorf("begin target sync tx: %w", err))
	}
	defer func() { _ = dstTx.Rollback(ctx) }()

	for i := len(snapshots) - 1; i >= 0; i-- {
		tbl := snapshots[i].spec.Name
		exists, err := TableExists(ctx, dstTx, tbl)
		if err != nil {
			return fail(fmt.Errorf("check target table %s: %w", tbl, err))
		}
		if exists {
			if _, err := dstTx.Exec(ctx, "DELETE FROM "+QuoteIdent(tbl)); err != nil {
				return fail(fmt.Errorf("clear target table %s: %w", tbl, err))
			}
		}
	}

	var totalRows int64
	for _, snap := range snapshots {
		if len(snap.rows) == 0 {
			if err := ResetTableSequences(ctx, dstTx, snap.spec.Name); err != nil {
				return fail(err)
			}
			report.TablesSynced++
			continue
		}
		quotedCols := make([]string, len(snap.columns))
		for i, c := range snap.columns {
			quotedCols[i] = QuoteIdent(c)
		}
		colList := strings.Join(quotedCols, ", ")
		tblIdent := QuoteIdent(snap.spec.Name)

		var selfRefUpdates []selfRefUpdate
		insertBatch := make([]string, 0, syncBatchSize)
		insertStmt := fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM json_populate_recordset(NULL::%s, $1::json)",
			tblIdent, colList, colList, tblIdent)

		flushInserts := func() error {
			if len(insertBatch) == 0 {
				return nil
			}
			if _, err := dstTx.Exec(ctx, insertStmt, joinJSONArray(insertBatch)); err != nil {
				return fmt.Errorf("batch insert rows into %s: %w", snap.spec.Name, err)
			}
			insertBatch = insertBatch[:0]
			return nil
		}

		for _, line := range snap.rows {
			insertLine := line
			if snap.spec.SelfRefColumn != "" {
				var obj map[string]any
				if err := json.Unmarshal([]byte(line), &obj); err == nil {
					if parentVal, ok := obj[snap.spec.SelfRefColumn]; ok && parentVal != nil {
						if idVal, hasID := obj["id"].(string); hasID {
							if pStr, isStr := parentVal.(string); isStr && pStr != "" {
								selfRefUpdates = append(selfRefUpdates, selfRefUpdate{ID: idVal, ParentID: pStr})
								obj[snap.spec.SelfRefColumn] = nil
								if stripped, mErr := json.Marshal(obj); mErr == nil {
									insertLine = string(stripped)
								}
							}
						}
					}
				}
			}

			insertBatch = append(insertBatch, insertLine)
			totalRows++
			if len(insertBatch) >= syncBatchSize {
				if err := flushInserts(); err != nil {
					return fail(err)
				}
			}
		}
		if err := flushInserts(); err != nil {
			return fail(err)
		}

		if len(selfRefUpdates) > 0 {
			selfRefCol := QuoteIdent(snap.spec.SelfRefColumn)
			updateStmt := fmt.Sprintf(
				"UPDATE %s AS t SET %s = u.parent_id FROM json_to_recordset($1::json) AS u(id text, parent_id text) WHERE t.id::text = u.id",
				tblIdent, selfRefCol,
			)
			for start := 0; start < len(selfRefUpdates); start += syncBatchSize {
				end := start + syncBatchSize
				if end > len(selfRefUpdates) {
					end = len(selfRefUpdates)
				}
				payload, err := json.Marshal(selfRefUpdates[start:end])
				if err != nil {
					return fail(fmt.Errorf("marshal self-ref updates for %s.%s: %w", snap.spec.Name, snap.spec.SelfRefColumn, err))
				}
				if _, err := dstTx.Exec(ctx, updateStmt, string(payload)); err != nil {
					return fail(fmt.Errorf("restore self-ref %s.%s: %w", snap.spec.Name, snap.spec.SelfRefColumn, err))
				}
			}
		}
		if err := ResetTableSequences(ctx, dstTx, snap.spec.Name); err != nil {
			return fail(err)
		}
		report.TablesSynced++
	}

	if err := dstTx.Commit(ctx); err != nil {
		return fail(fmt.Errorf("commit target sync tx: %w", err))
	}

	report.TotalRows = totalRows
	report.CompletedAt = m.nowFn().UTC()
	report.DurationMS = report.CompletedAt.Sub(report.StartedAt).Milliseconds()
	m.mu.Lock()
	cp := *report
	m.lastSync = &cp
	m.mu.Unlock()
	return report, nil
}
