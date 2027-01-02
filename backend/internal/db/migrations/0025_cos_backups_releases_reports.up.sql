-- Add object storage metadata columns for backups, agent releases, and system reports
-- so all persisted files are stored on COS/S3 when enabled.

ALTER TABLE backup_records
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local'
        CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_key TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_backup_records_s3
    ON backup_records (storage_backend, storage_bucket, started_at DESC)
    WHERE storage_backend = 's3';

ALTER TABLE node_releases
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local'
        CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_key TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_node_releases_s3
    ON node_releases (storage_backend, storage_bucket)
    WHERE storage_backend = 's3';

ALTER TABLE system_reports
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local'
        CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_key_md TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_key_json TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_system_reports_s3
    ON system_reports (storage_backend, storage_bucket)
    WHERE storage_backend = 's3';
