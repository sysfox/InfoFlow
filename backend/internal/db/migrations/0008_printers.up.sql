-- LAN 3D printers managed through InfoFlow sub-nodes (FlashForge & Bambu Lab).

CREATE TABLE IF NOT EXISTS node_printers (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    node_id         UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    brand           TEXT NOT NULL CHECK (brand IN ('flashforge', 'bambulab')),
    model           TEXT NOT NULL DEFAULT '',
    name            TEXT NOT NULL,
    serial          TEXT NOT NULL DEFAULT '',
    ip              TEXT NOT NULL DEFAULT '',
    port            INT NOT NULL DEFAULT 0 CHECK (port >= 0 AND port <= 65535),
    access_code_enc TEXT NOT NULL DEFAULT '',
    access_code_hint TEXT NOT NULL DEFAULT '',
    connection_mode TEXT NOT NULL DEFAULT 'lan' CHECK (connection_mode IN ('lan', 'cloud')),
    firmware_version TEXT NOT NULL DEFAULT '',
    verified        BOOLEAN NOT NULL DEFAULT FALSE,
    note            TEXT NOT NULL DEFAULT '',
    tags            JSONB NOT NULL DEFAULT '[]'::jsonb,
    extra           JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_state      TEXT NOT NULL DEFAULT 'offline',
    last_status     JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_seen_at    TIMESTAMPTZ,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_printers_ws ON node_printers (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_printers_node ON node_printers (node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_node_printers_node_serial
    ON node_printers (node_id, serial)
    WHERE serial <> '';
