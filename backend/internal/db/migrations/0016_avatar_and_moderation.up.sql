-- Add Tencent Cloud COS Data Infinite (CI) image moderation settings
-- and user avatar object storage metadata columns.

ALTER TABLE storage_settings
    ADD COLUMN IF NOT EXISTS moderation_enabled       BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS moderation_biz_type      TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS moderation_block_suspect BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS moderation_fail_open     BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS moderation_timeout_sec   INT     NOT NULL DEFAULT 5
        CHECK (moderation_timeout_sec >= 1 AND moderation_timeout_sec <= 30);

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS avatar_storage_backend TEXT NOT NULL DEFAULT ''
        CHECK (avatar_storage_backend IN ('', 'local', 's3')),
    ADD COLUMN IF NOT EXISTS avatar_storage_bucket  TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS avatar_storage_key     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS avatar_content_type    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS avatar_updated_at      TIMESTAMPTZ;
