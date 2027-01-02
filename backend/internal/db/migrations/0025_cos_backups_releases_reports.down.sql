-- Rollback object storage metadata columns for backups, agent releases, and system reports.

DROP INDEX IF EXISTS idx_system_reports_s3;
ALTER TABLE system_reports
    DROP COLUMN IF EXISTS storage_key_json,
    DROP COLUMN IF EXISTS storage_key_md,
    DROP COLUMN IF EXISTS storage_bucket,
    DROP COLUMN IF EXISTS storage_backend;

DROP INDEX IF EXISTS idx_node_releases_s3;
ALTER TABLE node_releases
    DROP COLUMN IF EXISTS storage_key,
    DROP COLUMN IF EXISTS storage_bucket,
    DROP COLUMN IF EXISTS storage_backend;

DROP INDEX IF EXISTS idx_backup_records_s3;
ALTER TABLE backup_records
    DROP COLUMN IF EXISTS storage_key,
    DROP COLUMN IF EXISTS storage_bucket,
    DROP COLUMN IF EXISTS storage_backend;
