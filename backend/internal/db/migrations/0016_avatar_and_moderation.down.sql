-- Rollback avatar storage columns and COS CI moderation settings.

ALTER TABLE users
    DROP COLUMN IF EXISTS avatar_updated_at,
    DROP COLUMN IF EXISTS avatar_content_type,
    DROP COLUMN IF EXISTS avatar_storage_key,
    DROP COLUMN IF EXISTS avatar_storage_bucket,
    DROP COLUMN IF EXISTS avatar_storage_backend;

ALTER TABLE storage_settings
    DROP COLUMN IF EXISTS moderation_timeout_sec,
    DROP COLUMN IF EXISTS moderation_fail_open,
    DROP COLUMN IF EXISTS moderation_block_suspect,
    DROP COLUMN IF EXISTS moderation_biz_type,
    DROP COLUMN IF EXISTS moderation_enabled;
