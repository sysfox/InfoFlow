-- Backup metadata and audit records

CREATE TABLE IF NOT EXISTS backup_records (
    id              UUID PRIMARY KEY,
    filename        TEXT NOT NULL UNIQUE,
    trigger_type    TEXT NOT NULL CHECK (trigger_type IN ('manual', 'scheduled', 'pre_migration', 'cli')),
    status          TEXT NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
    size_bytes      BIGINT NOT NULL DEFAULT 0,
    checksum_sha256 TEXT NOT NULL DEFAULT '',
    schema_version  TEXT NOT NULL DEFAULT '',
    db_node         TEXT NOT NULL DEFAULT 'primary',
    include_uploads BOOLEAN NOT NULL DEFAULT TRUE,
    upload_count    INT NOT NULL DEFAULT 0,
    table_counts    JSONB NOT NULL DEFAULT '{}'::jsonb,
    note            TEXT NOT NULL DEFAULT '',
    error_message   TEXT NOT NULL DEFAULT '',
    started_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at    TIMESTAMPTZ NULL
);

CREATE INDEX IF NOT EXISTS idx_backup_records_started ON backup_records (started_at DESC);
