-- Fine-grained instance-level system logs, extended periodic system reports,
-- and persisted periodic report schedule settings.

CREATE TABLE IF NOT EXISTS system_logs (
    id            UUID PRIMARY KEY,
    level         TEXT NOT NULL DEFAULT 'info' CHECK (level IN ('debug', 'info', 'warn', 'error', 'security')),
    category      TEXT NOT NULL,
    action        TEXT NOT NULL,
    outcome       TEXT NOT NULL DEFAULT 'success' CHECK (outcome IN ('success', 'failure', 'denied')),
    message       TEXT NOT NULL DEFAULT '',
    actor_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    actor_email   TEXT NOT NULL DEFAULT '',
    actor_name    TEXT NOT NULL DEFAULT '',
    workspace_id  UUID NULL REFERENCES workspaces(id) ON DELETE SET NULL,
    target_type   TEXT NOT NULL DEFAULT '',
    target_id     TEXT NOT NULL DEFAULT '',
    target_label  TEXT NOT NULL DEFAULT '',
    ip_address    TEXT NOT NULL DEFAULT '',
    user_agent    TEXT NOT NULL DEFAULT '',
    request_id    TEXT NOT NULL DEFAULT '',
    http_method   TEXT NOT NULL DEFAULT '',
    http_path     TEXT NOT NULL DEFAULT '',
    http_status   INT NULL,
    details       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_system_logs_created ON system_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_level_created ON system_logs (level, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_category_created ON system_logs (category, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_action_created ON system_logs (action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_outcome_created ON system_logs (outcome, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_actor_created ON system_logs (actor_user_id, created_at DESC) WHERE actor_user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_system_logs_ws_created ON system_logs (workspace_id, created_at DESC) WHERE workspace_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_system_logs_request_id ON system_logs (request_id) WHERE request_id <> '';

ALTER TABLE system_reports
    ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS period_type TEXT NOT NULL DEFAULT 'manual',
    ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'completed',
    ADD COLUMN IF NOT EXISTS error_message TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS generated_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS period_key TEXT NOT NULL DEFAULT '';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'system_reports_period_type_check'
    ) THEN
        ALTER TABLE system_reports
            ADD CONSTRAINT system_reports_period_type_check
            CHECK (period_type IN ('daily', 'weekly', 'monthly', 'manual'));
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'system_reports_status_check'
    ) THEN
        ALTER TABLE system_reports
            ADD CONSTRAINT system_reports_status_check
            CHECK (status IN ('completed', 'failed', 'running'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_system_reports_period_type_created
    ON system_reports (period_type, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_system_reports_status_created
    ON system_reports (status, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_system_reports_period_key_unique
    ON system_reports (period_key)
    WHERE period_key <> '' AND status IN ('running', 'completed');

CREATE TABLE IF NOT EXISTS report_schedule_settings (
    id               SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    period_type      TEXT NOT NULL DEFAULT 'daily' CHECK (period_type IN ('daily', 'weekly', 'monthly')),
    run_hour_utc     SMALLINT NOT NULL DEFAULT 2 CHECK (run_hour_utc >= 0 AND run_hour_utc <= 23),
    run_weekday      SMALLINT NOT NULL DEFAULT 1 CHECK (run_weekday >= 0 AND run_weekday <= 6),
    run_day_of_month SMALLINT NOT NULL DEFAULT 1 CHECK (run_day_of_month >= 1 AND run_day_of_month <= 28),
    retention_days   INT NOT NULL DEFAULT 90 CHECK (retention_days >= 7 AND retention_days <= 3650),
    last_run_at      TIMESTAMPTZ NULL,
    last_period_key  TEXT NOT NULL DEFAULT '',
    last_status      TEXT NOT NULL DEFAULT '',
    last_error       TEXT NOT NULL DEFAULT '',
    updated_by       UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO report_schedule_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
