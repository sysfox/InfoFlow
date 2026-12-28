-- Periodic operational log/metrics reports

CREATE TABLE IF NOT EXISTS system_reports (
    id               UUID PRIMARY KEY,
    trigger_type     TEXT NOT NULL CHECK (trigger_type IN ('scheduled', 'manual', 'cli')),
    period_start     TIMESTAMPTZ NOT NULL,
    period_end       TIMESTAMPTZ NOT NULL,
    summary_markdown TEXT NOT NULL,
    payload          JSONB NOT NULL,
    webhook_status   TEXT NOT NULL DEFAULT 'skipped',
    webhook_error    TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_system_reports_created ON system_reports (created_at DESC);
