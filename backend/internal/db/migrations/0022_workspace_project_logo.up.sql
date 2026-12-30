-- Add object storage metadata columns for workspace and project logos.

ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS logo_storage_backend TEXT NOT NULL DEFAULT ''
        CHECK (logo_storage_backend IN ('', 'local', 's3')),
    ADD COLUMN IF NOT EXISTS logo_storage_bucket  TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_storage_key     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_content_type    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_updated_at      TIMESTAMPTZ;

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS logo_storage_backend TEXT NOT NULL DEFAULT ''
        CHECK (logo_storage_backend IN ('', 'local', 's3')),
    ADD COLUMN IF NOT EXISTS logo_storage_bucket  TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_storage_key     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_content_type    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS logo_updated_at      TIMESTAMPTZ;
