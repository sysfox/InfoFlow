-- Compute nodes support: node kind classification, multi-workspace bindings,
-- per-node member permissions, streaming bundles, and compute job queue.

ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute')),
    ADD COLUMN IF NOT EXISTS compute_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS compute_capabilities JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE node_auth_codes
    ADD COLUMN IF NOT EXISTS node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute'));

ALTER TABLE node_releases
    ADD COLUMN IF NOT EXISTS agent_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (agent_kind IN ('gateway', 'compute'));

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_os_check;

ALTER TABLE node_releases
    ADD CONSTRAINT node_releases_os_check CHECK (os IN ('linux', 'windows'));

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_version_os_arch_key;

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_agent_kind_version_os_arch_key;

ALTER TABLE node_releases
    ADD CONSTRAINT node_releases_agent_kind_version_os_arch_key UNIQUE (agent_kind, version, os, arch);

DROP INDEX IF EXISTS idx_node_releases_latest;
CREATE INDEX IF NOT EXISTS idx_node_releases_latest
    ON node_releases (agent_kind, os, arch, is_latest, created_at DESC);

ALTER TABLE node_metrics
    ADD COLUMN IF NOT EXISTS gpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS gpu_mem_percent DOUBLE PRECISION NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS node_workspace_bindings (
    id               UUID PRIMARY KEY,
    node_id          UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    workspace_id     UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    display_name     TEXT NOT NULL DEFAULT '',
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    allow_mcp        BOOLEAN NOT NULL DEFAULT TRUE,
    allow_mcp_submit BOOLEAN NOT NULL DEFAULT TRUE,
    max_concurrency  INT NOT NULL DEFAULT 1 CHECK (max_concurrency >= 1 AND max_concurrency <= 64),
    storage_quota_gb INT NOT NULL DEFAULT 100 CHECK (storage_quota_gb >= 1 AND storage_quota_gb <= 102400),
    isolate_storage  BOOLEAN NOT NULL DEFAULT TRUE,
    isolate_python   BOOLEAN NOT NULL DEFAULT TRUE,
    shared_data_dirs JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (node_id, workspace_id)
);

CREATE INDEX IF NOT EXISTS idx_node_workspace_bindings_ws
    ON node_workspace_bindings (workspace_id, enabled);
CREATE INDEX IF NOT EXISTS idx_node_workspace_bindings_node
    ON node_workspace_bindings (node_id);

CREATE TABLE IF NOT EXISTS compute_node_members (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    node_id      UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    granted_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, node_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_compute_node_members_user
    ON compute_node_members (workspace_id, user_id);
CREATE INDEX IF NOT EXISTS idx_compute_node_members_node
    ON compute_node_members (workspace_id, node_id);

CREATE TABLE IF NOT EXISTS compute_bundles (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    node_id      UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    uploaded_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    filename     TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL CHECK (size_bytes >= 0),
    sha256       TEXT NOT NULL,
    storage_mode TEXT NOT NULL CHECK (storage_mode IN ('node_cached', 'purged')),
    expires_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_compute_bundles_ws_node_time
    ON compute_bundles (workspace_id, node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_compute_bundles_expiry
    ON compute_bundles (storage_mode, expires_at);

CREATE TABLE IF NOT EXISTS compute_jobs (
    id                        UUID PRIMARY KEY,
    workspace_id              UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    node_id                   UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    submitted_by              UUID REFERENCES users(id) ON DELETE SET NULL,
    source                    TEXT NOT NULL DEFAULT 'web' CHECK (source IN ('web', 'mcp', 'api')),
    name                      TEXT NOT NULL,
    command                   TEXT NOT NULL,
    env_preset                TEXT NOT NULL DEFAULT '',
    auto_install_requirements BOOLEAN NOT NULL DEFAULT FALSE,
    extra_env                 JSONB NOT NULL DEFAULT '{}'::jsonb,
    bundle_id                 UUID REFERENCES compute_bundles(id) ON DELETE SET NULL,
    working_subdir            TEXT NOT NULL DEFAULT '',
    output_subdir             TEXT NOT NULL DEFAULT 'outputs',
    status                    TEXT NOT NULL CHECK (status IN ('queued', 'preparing', 'running', 'cancelling', 'succeeded', 'failed', 'cancelled', 'timeout')),
    priority                  INT NOT NULL DEFAULT 0,
    timeout_sec               INT NOT NULL DEFAULT 86400 CHECK (timeout_sec >= 60 AND timeout_sec <= 604800),
    exit_code                 INT,
    error_message             TEXT NOT NULL DEFAULT '',
    log_tail                  TEXT NOT NULL DEFAULT '',
    artifacts_purged          BOOLEAN NOT NULL DEFAULT FALSE,
    artifacts_summary         JSONB NOT NULL DEFAULT '{}'::jsonb,
    gpu_peak_util             DOUBLE PRECISION,
    gpu_peak_mem_mb           BIGINT,
    queued_at                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at                TIMESTAMPTZ,
    finished_at               TIMESTAMPTZ,
    created_at                TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_compute_jobs_node_queue
    ON compute_jobs (node_id, priority DESC, queued_at ASC)
    WHERE status = 'queued';
CREATE INDEX IF NOT EXISTS idx_compute_jobs_node_status
    ON compute_jobs (node_id, status);
CREATE INDEX IF NOT EXISTS idx_compute_jobs_ws_time
    ON compute_jobs (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_compute_jobs_submitter
    ON compute_jobs (workspace_id, submitted_by, created_at DESC);
