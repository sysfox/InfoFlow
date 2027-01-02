package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	PeriodDaily   = "daily"
	PeriodWeekly  = "weekly"
	PeriodMonthly = "monthly"
	PeriodManual  = "manual"

	ReportStatusRunning   = "running"
	ReportStatusCompleted = "completed"
	ReportStatusFailed    = "failed"
)

// ErrReportAlreadyRunning is returned when a manual report generation is already in flight.
var ErrReportAlreadyRunning = errors.New("report generation already in progress")

// ErrReportDuplicatePeriod is returned when a scheduled report for the same period key already exists.
var ErrReportDuplicatePeriod = errors.New("report already exists for this period")

// ScheduleSettings stores persisted periodic report schedule configuration.
type ScheduleSettings struct {
	Enabled        bool       `json:"enabled"`
	PeriodType     string     `json:"period_type"`
	RunHourUTC     int        `json:"run_hour_utc"`
	RunWeekday     int        `json:"run_weekday"`
	RunDayOfMonth  int        `json:"run_day_of_month"`
	RetentionDays  int        `json:"retention_days"`
	LastRunAt      *time.Time `json:"last_run_at,omitempty"`
	LastPeriodKey  string     `json:"last_period_key,omitempty"`
	LastStatus     string     `json:"last_status,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	UpdatedBy      *uuid.UUID `json:"updated_by,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// SchedulePatch describes partial updates to report schedule settings.
type SchedulePatch struct {
	Enabled       *bool   `json:"enabled"`
	PeriodType    *string `json:"period_type"`
	RunHourUTC    *int    `json:"run_hour_utc"`
	RunWeekday    *int    `json:"run_weekday"`
	RunDayOfMonth *int    `json:"run_day_of_month"`
	RetentionDays *int    `json:"retention_days"`
}

// ReportFilter filters persisted system reports.
type ReportFilter struct {
	PeriodType string
	Status     string
	Query      string
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}

// DefaultScheduleSettings returns safe default schedule settings.
func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{
		Enabled:       true,
		PeriodType:    PeriodDaily,
		RunHourUTC:    2,
		RunWeekday:    1,
		RunDayOfMonth: 1,
		RetentionDays: 90,
	}
}

// ValidateScheduleSettings verifies schedule values are within supported bounds.
func ValidateScheduleSettings(s ScheduleSettings) error {
	switch s.PeriodType {
	case PeriodDaily, PeriodWeekly, PeriodMonthly:
	default:
		return fmt.Errorf("period_type must be daily, weekly, or monthly")
	}
	if s.RunHourUTC < 0 || s.RunHourUTC > 23 {
		return fmt.Errorf("run_hour_utc must be between 0 and 23")
	}
	if s.RunWeekday < 0 || s.RunWeekday > 6 {
		return fmt.Errorf("run_weekday must be between 0 (Sunday) and 6 (Saturday)")
	}
	if s.RunDayOfMonth < 1 || s.RunDayOfMonth > 28 {
		return fmt.Errorf("run_day_of_month must be between 1 and 28")
	}
	if s.RetentionDays < 7 || s.RetentionDays > 3650 {
		return fmt.Errorf("retention_days must be between 7 and 3650")
	}
	return nil
}

// ComputePeriodWindow computes the canonical period key, UTC [start, end), and human title
// for the most recently completed calendar period prior to now.
func ComputePeriodWindow(periodType string, now time.Time) (key string, start, end time.Time, title string) {
	u := now.UTC()
	dayStart := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)

	switch strings.ToLower(strings.TrimSpace(periodType)) {
	case PeriodDaily:
		start = dayStart.AddDate(0, 0, -1)
		end = dayStart
		dateStr := start.Format("2006-01-02")
		return "daily:" + dateStr, start, end, fmt.Sprintf("Daily Report — %s", dateStr)
	case PeriodWeekly:
		// ISO week starts Monday (offset 0 for Mon, 6 for Sun)
		offset := (int(dayStart.Weekday()) + 6) % 7
		thisWeekStart := dayStart.AddDate(0, 0, -offset)
		start = thisWeekStart.AddDate(0, 0, -7)
		end = thisWeekStart
		year, week := start.ISOWeek()
		keyStr := fmt.Sprintf("%04d-W%02d", year, week)
		return "weekly:" + keyStr, start, end, fmt.Sprintf("Weekly Report — %s", keyStr)
	case PeriodMonthly:
		thisMonthStart := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
		start = thisMonthStart.AddDate(0, -1, 0)
		end = thisMonthStart
		monthStr := start.Format("2006-01")
		return "monthly:" + monthStr, start, end, fmt.Sprintf("Monthly Report — %s", monthStr)
	default:
		end = u
		start = u.Add(-24 * time.Hour)
		return "", start, end, fmt.Sprintf("Manual Report — %s", u.Format("2006-01-02 15:04 UTC"))
	}
}

// IsScheduleDue evaluates whether a scheduled report should be generated at nowUTC.
func IsScheduleDue(cfg ScheduleSettings, now time.Time) (due bool, periodKey string, start, end time.Time, title string) {
	if !cfg.Enabled {
		return false, "", time.Time{}, time.Time{}, ""
	}
	u := now.UTC()
	if u.Hour() < cfg.RunHourUTC {
		return false, "", time.Time{}, time.Time{}, ""
	}
	switch cfg.PeriodType {
	case PeriodDaily:
		// Any time at/after run_hour_utc each day generates yesterday's daily report (deduped by period_key).
	case PeriodWeekly:
		if int(u.Weekday()) != cfg.RunWeekday {
			return false, "", time.Time{}, time.Time{}, ""
		}
	case PeriodMonthly:
		if u.Day() != cfg.RunDayOfMonth {
			return false, "", time.Time{}, time.Time{}, ""
		}
	default:
		return false, "", time.Time{}, time.Time{}, ""
	}
	periodKey, start, end, title = ComputePeriodWindow(cfg.PeriodType, u)
	if periodKey != "" && cfg.LastPeriodKey == periodKey && cfg.LastStatus == ReportStatusCompleted {
		return false, periodKey, start, end, title
	}
	return true, periodKey, start, end, title
}

// GetScheduleSettings fetches the persisted report schedule configuration from report_schedule_settings.
func (r *Reporter) GetScheduleSettings(ctx context.Context) (ScheduleSettings, error) {
	def := DefaultScheduleSettings()
	if r == nil || r.db == nil || r.db.ActivePool() == nil {
		return def, nil
	}
	var s ScheduleSettings
	err := r.db.QueryRow(ctx, `
		SELECT enabled, period_type, run_hour_utc, run_weekday, run_day_of_month,
		       retention_days, last_run_at, last_period_key, last_status, last_error,
		       updated_by, updated_at
		FROM report_schedule_settings
		WHERE id = 1
	`).Scan(
		&s.Enabled, &s.PeriodType, &s.RunHourUTC, &s.RunWeekday, &s.RunDayOfMonth,
		&s.RetentionDays, &s.LastRunAt, &s.LastPeriodKey, &s.LastStatus, &s.LastError,
		&s.UpdatedBy, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return def, nil
		}
		return def, err
	}
	return s, nil
}

// UpdateScheduleSettings validates and persists updates to report_schedule_settings on the write pool.
func (r *Reporter) UpdateScheduleSettings(ctx context.Context, updatedBy *uuid.UUID, patch SchedulePatch) (ScheduleSettings, error) {
	if r == nil || r.db == nil || r.db.ActivePool() == nil {
		return ScheduleSettings{}, errors.New("database unavailable")
	}
	cur, err := r.GetScheduleSettings(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		cur = DefaultScheduleSettings()
	}
	if patch.Enabled != nil {
		cur.Enabled = *patch.Enabled
	}
	if patch.PeriodType != nil {
		cur.PeriodType = strings.ToLower(strings.TrimSpace(*patch.PeriodType))
	}
	if patch.RunHourUTC != nil {
		cur.RunHourUTC = *patch.RunHourUTC
	}
	if patch.RunWeekday != nil {
		cur.RunWeekday = *patch.RunWeekday
	}
	if patch.RunDayOfMonth != nil {
		cur.RunDayOfMonth = *patch.RunDayOfMonth
	}
	if patch.RetentionDays != nil {
		cur.RetentionDays = *patch.RetentionDays
	}
	if err := ValidateScheduleSettings(cur); err != nil {
		return ScheduleSettings{}, err
	}

	var out ScheduleSettings
	err = r.db.QueryRow(ctx, `
		INSERT INTO report_schedule_settings (
			id, enabled, period_type, run_hour_utc, run_weekday, run_day_of_month,
			retention_days, updated_by, updated_at
		) VALUES (1, $1, $2, $3, $4, $5, $6, $7, NOW())
		ON CONFLICT (id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			period_type = EXCLUDED.period_type,
			run_hour_utc = EXCLUDED.run_hour_utc,
			run_weekday = EXCLUDED.run_weekday,
			run_day_of_month = EXCLUDED.run_day_of_month,
			retention_days = EXCLUDED.retention_days,
			updated_by = EXCLUDED.updated_by,
			updated_at = NOW()
		RETURNING enabled, period_type, run_hour_utc, run_weekday, run_day_of_month,
		          retention_days, last_run_at, last_period_key, last_status, last_error,
		          updated_by, updated_at
	`, cur.Enabled, cur.PeriodType, cur.RunHourUTC, cur.RunWeekday, cur.RunDayOfMonth,
		cur.RetentionDays, updatedBy).Scan(
		&out.Enabled, &out.PeriodType, &out.RunHourUTC, &out.RunWeekday, &out.RunDayOfMonth,
		&out.RetentionDays, &out.LastRunAt, &out.LastPeriodKey, &out.LastStatus, &out.LastError,
		&out.UpdatedBy, &out.UpdatedAt,
	)
	if err != nil {
		return ScheduleSettings{}, err
	}
	return out, nil
}

func (r *Reporter) recordScheduleRun(ctx context.Context, periodKey, status, errMsg string) {
	if r == nil || r.db == nil || r.db.ActivePool() == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := r.db.Exec(pctx, `
		UPDATE report_schedule_settings
		SET last_run_at = NOW(),
		    last_period_key = CASE WHEN $1 <> '' THEN $1 ELSE last_period_key END,
		    last_status = $2,
		    last_error = $3,
		    updated_at = NOW()
		WHERE id = 1
	`, periodKey, status, errMsg)
	if err != nil {
		slog.Warn("failed to update report_schedule_settings last run status", "err", err)
	}
}

// CleanupExpiredReports removes reports older than retentionDays and deletes their COS artifacts.
func (r *Reporter) CleanupExpiredReports(ctx context.Context, retentionDays int) (int64, error) {
	if r == nil || r.db == nil || r.db.ActivePool() == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	rows, err := r.db.Query(ctx, `
		DELETE FROM system_reports
		WHERE created_at < $1
		RETURNING storage_backend, storage_bucket, storage_key_md, storage_key_json
	`, cutoff)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type expiredObj struct {
		backend, bucket, keyMD, keyJSON string
	}
	var objs []expiredObj
	var count int64
	for rows.Next() {
		var o expiredObj
		if scanErr := rows.Scan(&o.backend, &o.bucket, &o.keyMD, &o.keyJSON); scanErr != nil {
			return count, scanErr
		}
		count++
		if o.backend == "s3" {
			objs = append(objs, o)
		}
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	for _, o := range objs {
		r.deleteReportObjects(ctx, o.backend, o.bucket, o.keyMD, o.keyJSON)
	}
	return count, nil
}
