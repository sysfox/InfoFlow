-- Rollback workspace and project logo object storage metadata columns.

ALTER TABLE projects
    DROP COLUMN IF EXISTS logo_updated_at,
    DROP COLUMN IF EXISTS logo_content_type,
    DROP COLUMN IF EXISTS logo_storage_key,
    DROP COLUMN IF EXISTS logo_storage_bucket,
    DROP COLUMN IF EXISTS logo_storage_backend;

ALTER TABLE workspaces
    DROP COLUMN IF EXISTS logo_updated_at,
    DROP COLUMN IF EXISTS logo_content_type,
    DROP COLUMN IF EXISTS logo_storage_key,
    DROP COLUMN IF EXISTS logo_storage_bucket,
    DROP COLUMN IF EXISTS logo_storage_backend;
