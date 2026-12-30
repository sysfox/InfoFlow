-- S3/COS object storage settings (singleton row id = 1), attachment storage metadata,
-- workspace-shared compute bundles, and archived compute job artifacts.

CREATE TABLE IF NOT EXISTS storage_settings (
    id                       SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled                  BOOLEAN NOT NULL DEFAULT FALSE,
    provider                 TEXT NOT NULL DEFAULT 'cos' CHECK (provider IN ('cos', 's3')),
    endpoint                 TEXT NOT NULL DEFAULT '',
    region                   TEXT NOT NULL DEFAULT '',
    bucket                   TEXT NOT NULL DEFAULT '',
    key_prefix               TEXT NOT NULL DEFAULT '',
    force_path_style         BOOLEAN NOT NULL DEFAULT FALSE,
    access_key_id_enc        TEXT NOT NULL DEFAULT '',
    secret_access_key_enc    TEXT NOT NULL DEFAULT '',
    cdn_base_url             TEXT NOT NULL DEFAULT '',
    cdn_auth_mode            TEXT NOT NULL DEFAULT 'presigned_s3' CHECK (cdn_auth_mode IN ('edgeone_type_a', 'edgeone_type_d', 'presigned_s3')),
    cdn_auth_key_enc         TEXT NOT NULL DEFAULT '',
    cdn_auth_param           TEXT NOT NULL DEFAULT 'sign',
    cdn_ts_param             TEXT NOT NULL DEFAULT 't',
    cdn_url_ttl_sec          INT NOT NULL DEFAULT 600 CHECK (cdn_url_ttl_sec >= 60 AND cdn_url_ttl_sec <= 86400),
    upload_url_ttl_sec       INT NOT NULL DEFAULT 900 CHECK (upload_url_ttl_sec >= 60 AND upload_url_ttl_sec <= 3600),
    output_archive_enabled   BOOLEAN NOT NULL DEFAULT TRUE,
    output_max_archive_mb    INT NOT NULL DEFAULT 1024 CHECK (output_max_archive_mb >= 1 AND output_max_archive_mb <= 51200),
    output_max_archive_files INT NOT NULL DEFAULT 1000 CHECK (output_max_archive_files >= 1 AND output_max_archive_files <= 10000),
    retention_days           INT NOT NULL DEFAULT 30 CHECK (retention_days >= 0 AND retention_days <= 3650),
    updated_by               UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at               TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO storage_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

ALTER TABLE attachments
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local' CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_category TEXT NOT NULL DEFAULT 'other',
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '';

ALTER TABLE compute_bundles
    ALTER COLUMN node_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local' CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_key TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS upload_status TEXT NOT NULL DEFAULT 'ready' CHECK (upload_status IN ('pending', 'ready', 'failed'));

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_node_id_fkey;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_storage_mode_check;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_storage_mode_check
        CHECK (storage_mode IN ('node_cached', 's3_stored', 'purged'));

CREATE INDEX IF NOT EXISTS idx_compute_bundles_ws_s3
    ON compute_bundles (workspace_id, created_at DESC)
    WHERE storage_mode = 's3_stored' AND upload_status = 'ready';

CREATE INDEX IF NOT EXISTS idx_compute_bundles_s3_expiry
    ON compute_bundles (storage_mode, expires_at)
    WHERE storage_mode = 's3_stored';

ALTER TABLE compute_jobs
    ALTER COLUMN node_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS node_name_snapshot TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_storage_backend TEXT NOT NULL DEFAULT 'node' CHECK (artifacts_storage_backend IN ('node', 's3')),
    ADD COLUMN IF NOT EXISTS artifacts_storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_storage_prefix TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_archive_status TEXT NOT NULL DEFAULT 'none' CHECK (artifacts_archive_status IN ('none', 'pending', 'uploading', 'archived', 'skipped_limit', 'failed')),
    ADD COLUMN IF NOT EXISTS artifacts_archive_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_manifest JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS artifacts_archived_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS artifacts_expires_at TIMESTAMPTZ;

ALTER TABLE compute_jobs
    DROP CONSTRAINT IF EXISTS compute_jobs_node_id_fkey;
ALTER TABLE compute_jobs
    ADD CONSTRAINT compute_jobs_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

-- Only non-null node_id participates in the per-node queue index.
DROP INDEX IF EXISTS idx_compute_jobs_node_queue;
CREATE INDEX IF NOT EXISTS idx_compute_jobs_node_queue
    ON compute_jobs (node_id, priority DESC, queued_at ASC)
    WHERE status = 'queued' AND node_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_compute_jobs_artifacts_expiry
    ON compute_jobs (artifacts_storage_backend, artifacts_expires_at)
    WHERE artifacts_storage_backend = 's3' AND artifacts_purged = FALSE;
