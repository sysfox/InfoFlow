package node

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

// parseNextRun computes the next UTC trigger time for either:
// - "@every <duration>" (e.g. "@every 5m", "@every 1h")
// - standard 5-field cron ("min hour dom mon dow") supporting "*", "*/N", single numbers, comma lists, and ranges ("a-b").
func parseNextRun(expr string, after time.Time) (time.Time, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return time.Time{}, errors.New("empty schedule expression")
	}
	if strings.HasPrefix(expr, "@every ") {
		durStr := strings.TrimSpace(strings.TrimPrefix(expr, "@every "))
		d, err := time.ParseDuration(durStr)
		if err != nil || d < 30*time.Second {
			return time.Time{}, errors.New("@every duration must be valid and at least 30s")
		}
		return after.UTC().Add(d), nil
	}

	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return time.Time{}, errors.New("cron expression must have 5 fields or use @every <duration>")
	}
	minSet, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, err
	}
	hourSet, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, err
	}
	domSet, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, err
	}
	monSet, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, err
	}
	dowSet, err := parseCronField(fields[4], 0, 6)
	if err != nil {
		return time.Time{}, err
	}

	candidate := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := candidate.Add(366 * 24 * time.Hour)
	for !candidate.After(limit) {
		if monSet[int(candidate.Month())] &&
			domSet[candidate.Day()] &&
			dowSet[int(candidate.Weekday())] &&
			hourSet[candidate.Hour()] &&
			minSet[candidate.Minute()] {
			return candidate, nil
		}
		candidate = candidate.Add(time.Minute)
	}
	return time.Time{}, errors.New("cron expression did not match any time within 1 year")
}

func parseCronField(field string, minVal, maxVal int) (map[int]bool, error) {
	out := make(map[int]bool)
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		step := 1
		if idx := strings.Index(part, "/"); idx >= 0 {
			s, err := strconv.Atoi(part[idx+1:])
			if err != nil || s <= 0 {
				return nil, errors.New("invalid cron step: " + part)
			}
			step = s
			part = part[:idx]
		}
		lo, hi := minVal, maxVal
		if part != "*" {
			if idx := strings.Index(part, "-"); idx >= 0 {
				a, err1 := strconv.Atoi(part[:idx])
				b, err2 := strconv.Atoi(part[idx+1:])
				if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
					return nil, errors.New("invalid cron range: " + part)
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(part)
				if err != nil || v < minVal || v > maxVal {
					return nil, errors.New("invalid cron value: " + part)
				}
				lo = v
				if step == 1 {
					hi = v
				}
			}
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, errors.New("empty cron field: " + field)
	}
	return out, nil
}

type taskUpsertRequest struct {
	Name          string      `json:"name"`
	Command       string      `json:"command"`
	WorkingDir    string      `json:"working_dir"`
	TimeoutSec    int         `json:"timeout_sec"`
	CronExpr      string      `json:"cron_expr"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	TargetGroup   string      `json:"target_group"`
	Enabled       *bool       `json:"enabled"`
}

type taskUpdateRequest struct {
	Name          *string     `json:"name"`
	Command       *string     `json:"command"`
	WorkingDir    *string     `json:"working_dir"`
	TimeoutSec    *int        `json:"timeout_sec"`
	CronExpr      *string     `json:"cron_expr"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	TargetGroup   *string     `json:"target_group"`
	Enabled       *bool       `json:"enabled"`
}

func applyTaskUpdate(existing NodeTaskDTO, req taskUpdateRequest, now time.Time) (NodeTaskDTO, error) {
	updated := existing
	if req.Name != nil {
		if trimmed := strings.TrimSpace(*req.Name); trimmed != "" {
			updated.Name = trimmed
		}
	}
	if req.Command != nil {
		if trimmed := strings.TrimSpace(*req.Command); trimmed != "" {
			updated.Command = trimmed
		}
	}
	if req.WorkingDir != nil {
		updated.WorkingDir = strings.TrimSpace(*req.WorkingDir)
	}
	if req.TimeoutSec != nil && *req.TimeoutSec > 0 && *req.TimeoutSec <= 3600 {
		updated.TimeoutSec = *req.TimeoutSec
	}
	if req.CronExpr != nil {
		updated.CronExpr = strings.TrimSpace(*req.CronExpr)
	}
	if req.TargetNodeIDs != nil {
		updated.TargetNodeIDs = req.TargetNodeIDs
	}
	if req.TargetGroup != nil {
		updated.TargetGroup = strings.TrimSpace(*req.TargetGroup)
	}
	if req.Enabled != nil {
		updated.Enabled = *req.Enabled
	}

	updated.NextRunAt = nil
	if updated.CronExpr != "" {
		nt, pErr := parseNextRun(updated.CronExpr, now)
		if pErr != nil {
			return NodeTaskDTO{}, httpx.BadRequest("INVALID_CRON", pErr.Error())
		}
		if updated.Enabled {
			updated.NextRunAt = &nt
		}
	}
	return updated, nil
}

func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
		       target_node_ids, target_group, enabled, last_run_at, next_run_at,
		       created_by, created_at, updated_at
		FROM node_tasks
		WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeTaskDTO, 0)
	for rows.Next() {
		dto, scanErr := scanTaskDTO(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, int64(len(list)), len(list), 0)
}

func scanTaskDTO(row interface{ Scan(dest ...any) error }) (NodeTaskDTO, error) {
	var dto NodeTaskDTO
	var rawIDs []byte
	err := row.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.Command, &dto.WorkingDir,
		&dto.TimeoutSec, &dto.CronExpr, &rawIDs, &dto.TargetGroup, &dto.Enabled,
		&dto.LastRunAt, &dto.NextRunAt, &dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		return dto, err
	}
	if len(rawIDs) > 0 {
		_ = json.Unmarshal(rawIDs, &dto.TargetNodeIDs)
	}
	if dto.TargetNodeIDs == nil {
		dto.TargetNodeIDs = []uuid.UUID{}
	}
	return dto, nil
}

func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req taskUpsertRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Command = strings.TrimSpace(req.Command)
	req.CronExpr = strings.TrimSpace(req.CronExpr)
	if req.Name == "" || req.Command == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TASK", "name and command are required"))
		return
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 60
	} else if req.TimeoutSec > 3600 {
		req.TimeoutSec = 3600
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	var nextRun *time.Time
	if req.CronExpr != "" && enabled {
		nt, pErr := parseNextRun(req.CronExpr, time.Now().UTC())
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_CRON", pErr.Error()))
			return
		}
		nextRun = &nt
	} else if req.CronExpr != "" {
		if _, pErr := parseNextRun(req.CronExpr, time.Now().UTC()); pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_CRON", pErr.Error()))
			return
		}
	}

	if err := h.ensureGatewayTargetNodes(r.Context(), wsID, req.TargetNodeIDs); err != nil {
		httpx.WriteError(w, err)
		return
	}
	idsBytes, _ := json.Marshal(req.TargetNodeIDs)
	if len(idsBytes) == 0 || string(idsBytes) == "null" {
		idsBytes = []byte("[]")
	}

	row := h.db.QueryRow(r.Context(), `
		INSERT INTO node_tasks (id, workspace_id, name, command, working_dir, timeout_sec, cron_expr, target_node_ids, target_group, enabled, next_run_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
		          target_node_ids, target_group, enabled, last_run_at, next_run_at,
		          created_by, created_at, updated_at
	`, id.New(), wsID, req.Name, req.Command, strings.TrimSpace(req.WorkingDir), req.TimeoutSec, req.CronExpr, idsBytes, strings.TrimSpace(req.TargetGroup), enabled, nextRun, p.UserID)
	dto, err := scanTaskDTO(row)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "task.create", dto.Name, map[string]any{"cron": dto.CronExpr}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusCreated, dto)
}

func (h *Handler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	taskID, err := httpx.ParseUUIDParam(r, "taskId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req taskUpdateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var existing NodeTaskDTO
	row := h.db.QueryRow(r.Context(), `
		SELECT id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
		       target_node_ids, target_group, enabled, last_run_at, next_run_at,
		       created_by, created_at, updated_at
		FROM node_tasks WHERE id = $1 AND workspace_id = $2
	`, taskID, wsID)
	existing, err = scanTaskDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("task not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	merged, err := applyTaskUpdate(existing, req, time.Now().UTC())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureGatewayTargetNodes(r.Context(), wsID, merged.TargetNodeIDs); err != nil {
		httpx.WriteError(w, err)
		return
	}

	idsBytes, _ := json.Marshal(merged.TargetNodeIDs)
	if len(idsBytes) == 0 || string(idsBytes) == "null" {
		idsBytes = []byte("[]")
	}
	row = h.db.QueryRow(r.Context(), `
		UPDATE node_tasks SET
			name = $3, command = $4, working_dir = $5, timeout_sec = $6,
			cron_expr = $7, target_node_ids = $8, target_group = $9,
			enabled = $10, next_run_at = $11, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
		          target_node_ids, target_group, enabled, last_run_at, next_run_at,
		          created_by, created_at, updated_at
	`, taskID, wsID, merged.Name, merged.Command, merged.WorkingDir, merged.TimeoutSec, merged.CronExpr, idsBytes, merged.TargetGroup, merged.Enabled, merged.NextRunAt)
	dto, err := scanTaskDTO(row)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "task.update", dto.Name, map[string]any{
		"task_id": dto.ID.String(),
		"cron":    dto.CronExpr,
		"enabled": dto.Enabled,
	}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) DeleteTask(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	taskID, err := httpx.ParseUUIDParam(r, "taskId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM node_tasks WHERE id = $1 AND workspace_id = $2`, taskID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("task not found"))
		return
	}
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "task.delete", taskID.String(), nil, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) RunTaskNow(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	taskID, err := httpx.ParseUUIDParam(r, "taskId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	row := h.db.QueryRow(r.Context(), `
		SELECT id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
		       target_node_ids, target_group, enabled, last_run_at, next_run_at,
		       created_by, created_at, updated_at
		FROM node_tasks WHERE id = $1 AND workspace_id = $2
	`, taskID, wsID)
	task, err := scanTaskDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("task not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	runs := h.dispatchTask(r.Context(), task, &p.UserID, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, runs)
}

func (h *Handler) dispatchTask(ctx context.Context, task NodeTaskDTO, actorID *uuid.UUID, sourceIP string) []NodeTaskRunDTO {
	targets, err := h.resolveTargetNodes(ctx, task.WorkspaceID, task.TargetNodeIDs, task.TargetGroup)
	if err != nil {
		slog.Warn("failed to resolve targets for task", "task_id", task.ID, "err", err)
		return []NodeTaskRunDTO{}
	}
	_, _ = h.db.Exec(ctx, `UPDATE node_tasks SET last_run_at = NOW(), updated_at = NOW() WHERE id = $1`, task.ID)

	tid := task.ID
	runs := make([]NodeTaskRunDTO, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i, n := range targets {
		wg.Add(1)
		go func(idx int, nodeDTO NodeDTO) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			runs[idx] = h.executeAndRecordRun(ctx, task.WorkspaceID, &tid, nodeDTO, task.Command, task.WorkingDir, task.TimeoutSec, actorID, sourceIP)
		}(i, n)
	}
	wg.Wait()
	return runs
}

func (h *Handler) ListTaskRuns(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 30, 100)
	var nodeFilter *uuid.UUID
	if raw := r.URL.Query().Get("node_id"); raw != "" {
		u, pErr := id.Parse(raw)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id"))
			return
		}
		nodeFilter = &u
	}

	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM node_task_runs r
		LEFT JOIN nodes n ON n.id = r.node_id
		WHERE r.workspace_id = $1
		  AND ($2::uuid IS NULL OR r.node_id = $2)
		  AND (n.id IS NULL OR n.node_kind = 'gateway')
	`, wsID, nodeFilter).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT r.id, r.workspace_id, r.task_id, r.node_id, COALESCE(n.name, ''),
		       r.command, r.working_dir, r.status, r.exit_code, r.stdout, r.stderr,
		       r.duration_ms, r.triggered_by, r.started_at, r.finished_at, r.created_at
		FROM node_task_runs r
		LEFT JOIN nodes n ON n.id = r.node_id
		WHERE r.workspace_id = $1
		  AND ($2::uuid IS NULL OR r.node_id = $2)
		  AND (n.id IS NULL OR n.node_kind = 'gateway')
		ORDER BY r.created_at DESC
		LIMIT $3 OFFSET $4
	`, wsID, nodeFilter, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]NodeTaskRunDTO, 0)
	for rows.Next() {
		var it NodeTaskRunDTO
		if scanErr := rows.Scan(
			&it.ID, &it.WorkspaceID, &it.TaskID, &it.NodeID, &it.NodeName,
			&it.Command, &it.WorkingDir, &it.Status, &it.ExitCode, &it.Stdout, &it.Stderr,
			&it.DurationMS, &it.TriggeredBy, &it.StartedAt, &it.FinishedAt, &it.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

const maxConcurrentScheduledTasks = 16

// StartTaskScheduler runs due cron/interval tasks in the background.
func (h *Handler) StartTaskScheduler(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	jobSem := make(chan struct{}, maxConcurrentScheduledTasks)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rows, err := h.db.Query(ctx, `
				SELECT id, workspace_id, name, command, working_dir, timeout_sec, cron_expr,
				       target_node_ids, target_group, enabled, last_run_at, next_run_at,
				       created_by, created_at, updated_at
				FROM node_tasks
				WHERE enabled = TRUE AND next_run_at IS NOT NULL AND next_run_at <= NOW()
				ORDER BY next_run_at ASC
				LIMIT 20
			`)
			if err != nil {
				continue
			}
			var due []NodeTaskDTO
			for rows.Next() {
				if dto, sErr := scanTaskDTO(rows); sErr == nil {
					due = append(due, dto)
				}
			}
			if rErr := rows.Err(); rErr != nil {
				slog.Warn("task scheduler row iteration failed", "err", rErr)
			}
			rows.Close()

		taskLoop:
			for _, task := range due {
				select {
				case <-ctx.Done():
					return
				case jobSem <- struct{}{}:
				default:
					slog.Warn("task scheduler concurrency limit reached; deferring remaining due tasks")
					break taskLoop
				}

				nextRun, pErr := parseNextRun(task.CronExpr, time.Now().UTC())
				if pErr != nil {
					<-jobSem
					_, _ = h.db.Exec(ctx, `UPDATE node_tasks SET enabled = FALSE, next_run_at = NULL WHERE id = $1`, task.ID)
					continue
				}
				// Advance next_run_at atomically before dispatching to avoid duplicate runs.
				tag, err := h.db.Exec(ctx, `
					UPDATE node_tasks SET next_run_at = $2, last_run_at = NOW(), updated_at = NOW()
					WHERE id = $1 AND next_run_at <= NOW()
				`, task.ID, nextRun)
				if err != nil || tag.RowsAffected() == 0 {
					<-jobSem
					continue
				}
				go func(t NodeTaskDTO) {
					defer func() { <-jobSem }()
					runTimeout := time.Duration(t.TimeoutSec+60) * time.Second
					if runTimeout < 2*time.Minute {
						runTimeout = 2 * time.Minute
					}
					if runTimeout > 65*time.Minute {
						runTimeout = 65 * time.Minute
					}
					runCtx, cancel := context.WithTimeout(ctx, runTimeout)
					defer cancel()
					h.dispatchTask(runCtx, t, nil, "scheduler")
				}(task)
			}
		}
	}
}
