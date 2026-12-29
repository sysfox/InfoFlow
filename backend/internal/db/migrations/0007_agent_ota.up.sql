-- Sub-node Agent OTA update settings (singleton row id = 1).

CREATE TABLE IF NOT EXISTS agent_ota_settings (
    id                     SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    update_base_url        TEXT NOT NULL DEFAULT '',
    auto_check_enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    check_interval_minutes INT NOT NULL DEFAULT 360 CHECK (check_interval_minutes >= 5 AND check_interval_minutes <= 43200),
    auto_sync_releases     BOOLEAN NOT NULL DEFAULT TRUE,
    auto_update_nodes      BOOLEAN NOT NULL DEFAULT FALSE,
    updated_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO agent_ota_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
