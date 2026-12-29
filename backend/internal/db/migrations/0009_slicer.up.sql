-- Workspace slicer presets and optional external OrcaSlicer worker configurations.

CREATE TABLE IF NOT EXISTS slicer_presets (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL CHECK (kind IN ('printer', 'filament', 'process')),
    brand        TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL,
    base_id      TEXT NOT NULL DEFAULT '',
    settings     JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_default   BOOLEAN NOT NULL DEFAULT FALSE,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_slicer_presets_ws
    ON slicer_presets (workspace_id, kind, created_at DESC);

CREATE TABLE IF NOT EXISTS slicer_workers (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    mode            TEXT NOT NULL CHECK (mode IN ('remote_proxy', 'browser_direct')),
    endpoint_url    TEXT NOT NULL,
    auth_token_enc  TEXT NOT NULL DEFAULT '',
    auth_token_hint TEXT NOT NULL DEFAULT '',
    is_default      BOOLEAN NOT NULL DEFAULT FALSE,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    last_status     TEXT NOT NULL DEFAULT 'unknown',
    last_version    TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_slicer_workers_ws
    ON slicer_workers (workspace_id, created_at DESC);
