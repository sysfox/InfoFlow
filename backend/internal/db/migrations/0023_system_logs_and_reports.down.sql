-- Rollback 0023_system_logs_and_reports

DROP TABLE IF EXISTS report_schedule_settings;

DROP INDEX IF EXISTS idx_system_reports_period_key_unique;
DROP INDEX IF EXISTS idx_system_reports_status_created;
DROP INDEX IF EXISTS idx_system_reports_period_type_created;

ALTER TABLE system_reports
    DROP CONSTRAINT IF EXISTS system_reports_status_check,
    DROP CONSTRAINT IF EXISTS system_reports_period_type_check;

ALTER TABLE system_reports
    DROP COLUMN IF EXISTS period_key,
    DROP COLUMN IF EXISTS generated_by,
    DROP COLUMN IF EXISTS error_message,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS period_type,
    DROP COLUMN IF EXISTS title;

DROP TABLE IF EXISTS system_logs;
