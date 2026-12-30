-- Rollback S3/COS storage settings and schema extensions.

DROP INDEX IF EXISTS idx_compute_jobs_artifacts_expiry;

DROP INDEX IF EXISTS idx_compute_jobs_node_queue;
CREATE INDEX IF NOT EXISTS idx_compute_jobs_node_queue
    ON compute_jobs (node_id, priority DESC, queued_at ASC)
    WHERE status = 'queued';

DELETE FROM compute_jobs WHERE node_id IS NULL;

ALTER TABLE compute_jobs
    DROP CONSTRAINT IF EXISTS compute_jobs_node_id_fkey;
ALTER TABLE compute_jobs
    ADD CONSTRAINT compute_jobs_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE compute_jobs
    DROP COLUMN IF EXISTS artifacts_expires_at,
    DROP COLUMN IF EXISTS artifacts_archived_at,
    DROP COLUMN IF EXISTS artifacts_manifest,
    DROP COLUMN IF EXISTS artifacts_archive_error,
    DROP COLUMN IF EXISTS artifacts_archive_status,
    DROP COLUMN IF EXISTS artifacts_storage_prefix,
    DROP COLUMN IF EXISTS artifacts_storage_bucket,
    DROP COLUMN IF EXISTS artifacts_storage_backend,
    DROP COLUMN IF EXISTS node_name_snapshot,
    ALTER COLUMN node_id SET NOT NULL;

DROP INDEX IF EXISTS idx_compute_bundles_s3_expiry;
DROP INDEX IF EXISTS idx_compute_bundles_ws_s3;

DELETE FROM compute_bundles WHERE node_id IS NULL OR storage_mode = 's3_stored';

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_storage_mode_check;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_storage_mode_check
        CHECK (storage_mode IN ('node_cached', 'purged'));

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_node_id_fkey;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE compute_bundles
    DROP COLUMN IF EXISTS upload_status,
    DROP COLUMN IF EXISTS storage_bucket,
    DROP COLUMN IF EXISTS storage_key,
    DROP COLUMN IF EXISTS storage_backend,
    ALTER COLUMN node_id SET NOT NULL;

ALTER TABLE attachments
    DROP COLUMN IF EXISTS storage_bucket,
    DROP COLUMN IF EXISTS storage_category,
    DROP COLUMN IF EXISTS storage_backend;

DROP TABLE IF EXISTS storage_settings;
