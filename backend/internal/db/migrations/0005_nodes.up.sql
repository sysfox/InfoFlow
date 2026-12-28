-- Sub-node management: authorization codes, managed nodes, telemetry, releases,
-- batch/cron tasks, service monitors, alert rules/events, and audit logs.

CREATE TABLE IF NOT EXISTS node_releases (
    id            UUID PRIMARY KEY,
    version       TEXT NOT NULL,
    os            TEXT NOT NULL DEFAULT 'linux',
    arch          TEXT NOT NULL CHECK (arch IN ('amd64', 'arm64')),
    filename      TEXT NOT NULL,
    storage_path  TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    signature     TEXT NOT NULL,
    size_bytes    BIGINT NOT NULL CHECK (size_bytes >= 0),
    release_notes TEXT NOT NULL DEFAULT '',
    is_latest     BOOLEAN NOT NULL DEFAULT FALSE,
    uploaded_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (version, os, arch)
);

CREATE INDEX IF NOT EXISTS idx_node_releases_latest ON node_releases (os, arch, is_latest, created_at DESC);

CREATE TABLE IF NOT EXISTS node_auth_codes (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    label        TEXT NOT NULL,
    code_prefix  TEXT NOT NULL,
    code_hash    TEXT NOT NULL UNIQUE,
    node_group   TEXT NOT NULL DEFAULT 'default',
    max_uses     INT NOT NULL DEFAULT 1 CHECK (max_uses >= 1),
    used_count   INT NOT NULL DEFAULT 0 CHECK (used_count >= 0),
    expires_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_auth_codes_ws ON node_auth_codes (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS nodes (
    id                UUID PRIMARY KEY,
    workspace_id      UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    auth_code_id      UUID REFERENCES node_auth_codes(id) ON DELETE SET NULL,
    name              TEXT NOT NULL,
    node_group        TEXT NOT NULL DEFAULT 'default',
    tags              JSONB NOT NULL DEFAULT '[]'::jsonb,
    note              TEXT NOT NULL DEFAULT '',
    machine_id        TEXT NOT NULL DEFAULT '',
    token_hash        TEXT NOT NULL UNIQUE,
    status            TEXT NOT NULL DEFAULT 'offline' CHECK (status IN ('online', 'offline', 'revoked')),
    auto_update       BOOLEAN NOT NULL DEFAULT TRUE,
    allow_remote_exec BOOLEAN NOT NULL DEFAULT TRUE,
    allow_terminal    BOOLEAN NOT NULL DEFAULT TRUE,
    allow_file_manage BOOLEAN NOT NULL DEFAULT TRUE,
    hostname          TEXT NOT NULL DEFAULT '',
    os_name           TEXT NOT NULL DEFAULT '',
    os_version        TEXT NOT NULL DEFAULT '',
    kernel_version    TEXT NOT NULL DEFAULT '',
    arch              TEXT NOT NULL DEFAULT '',
    platform          TEXT NOT NULL DEFAULT '',
    virtualization    TEXT NOT NULL DEFAULT '',
    cpu_model         TEXT NOT NULL DEFAULT '',
    cpu_cores         INT NOT NULL DEFAULT 0,
    mem_total_bytes   BIGINT NOT NULL DEFAULT 0,
    swap_total_bytes  BIGINT NOT NULL DEFAULT 0,
    disk_total_bytes  BIGINT NOT NULL DEFAULT 0,
    ip_addresses      JSONB NOT NULL DEFAULT '[]'::jsonb,
    public_ip         TEXT NOT NULL DEFAULT '',
    agent_version     TEXT NOT NULL DEFAULT '',
    latest_metrics    JSONB NOT NULL DEFAULT '{}'::jsonb,
    net_total_in      BIGINT NOT NULL DEFAULT 0,
    net_total_out     BIGINT NOT NULL DEFAULT 0,
    last_seen_at      TIMESTAMPTZ,
    enrolled_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_nodes_ws_status ON nodes (workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_nodes_ws_group ON nodes (workspace_id, node_group);

CREATE TABLE IF NOT EXISTS node_metrics (
    id               BIGSERIAL PRIMARY KEY,
    node_id          UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    recorded_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    cpu_percent      DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_percent      DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    load1            DOUBLE PRECISION NOT NULL DEFAULT 0,
    load5            DOUBLE PRECISION NOT NULL DEFAULT 0,
    load15           DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_in_speed     BIGINT NOT NULL DEFAULT 0,
    net_out_speed    BIGINT NOT NULL DEFAULT 0,
    net_total_in     BIGINT NOT NULL DEFAULT 0,
    net_total_out    BIGINT NOT NULL DEFAULT 0,
    disk_read_speed  BIGINT NOT NULL DEFAULT 0,
    disk_write_speed BIGINT NOT NULL DEFAULT 0,
    tcp_conns        INT NOT NULL DEFAULT 0,
    udp_conns        INT NOT NULL DEFAULT 0,
    process_count    INT NOT NULL DEFAULT 0,
    uptime_sec       BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_node_metrics_node_time ON node_metrics (node_id, recorded_at DESC);

CREATE TABLE IF NOT EXISTS node_tasks (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    command         TEXT NOT NULL,
    working_dir     TEXT NOT NULL DEFAULT '',
    timeout_sec     INT NOT NULL DEFAULT 60 CHECK (timeout_sec >= 1 AND timeout_sec <= 3600),
    cron_expr       TEXT NOT NULL DEFAULT '',
    target_node_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    target_group    TEXT NOT NULL DEFAULT '',
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    last_run_at     TIMESTAMPTZ,
    next_run_at     TIMESTAMPTZ,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_tasks_ws ON node_tasks (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_tasks_due ON node_tasks (enabled, next_run_at) WHERE enabled = TRUE AND next_run_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS node_task_runs (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    task_id      UUID REFERENCES node_tasks(id) ON DELETE SET NULL,
    node_id      UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    command      TEXT NOT NULL,
    working_dir  TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'timeout', 'offline')),
    exit_code    INT,
    stdout       TEXT NOT NULL DEFAULT '',
    stderr       TEXT NOT NULL DEFAULT '',
    duration_ms  BIGINT NOT NULL DEFAULT 0,
    triggered_by UUID REFERENCES users(id) ON DELETE SET NULL,
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_task_runs_ws_time ON node_task_runs (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_task_runs_node_time ON node_task_runs (node_id, created_at DESC);

CREATE TABLE IF NOT EXISTS node_monitors (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    monitor_type    TEXT NOT NULL CHECK (monitor_type IN ('tcp', 'http')),
    target          TEXT NOT NULL,
    interval_sec    INT NOT NULL DEFAULT 60 CHECK (interval_sec >= 5 AND interval_sec <= 3600),
    timeout_sec     INT NOT NULL DEFAULT 5 CHECK (timeout_sec >= 1 AND timeout_sec <= 60),
    target_node_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_monitors_ws ON node_monitors (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS node_monitor_results (
    id          BIGSERIAL PRIMARY KEY,
    monitor_id  UUID NOT NULL REFERENCES node_monitors(id) ON DELETE CASCADE,
    node_id     UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    success     BOOLEAN NOT NULL,
    latency_ms  INT NOT NULL DEFAULT 0,
    status_code INT NOT NULL DEFAULT 0,
    error_msg   TEXT NOT NULL DEFAULT '',
    checked_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_monitor_results_mon_time ON node_monitor_results (monitor_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_monitor_results_node_time ON node_monitor_results (node_id, checked_at DESC);

CREATE TABLE IF NOT EXISTS node_alert_rules (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    metric          TEXT NOT NULL CHECK (metric IN ('offline', 'cpu', 'memory', 'disk', 'load1', 'net_traffic')),
    operator        TEXT NOT NULL CHECK (operator IN ('gt', 'lt', 'eq')),
    threshold       DOUBLE PRECISION NOT NULL DEFAULT 0,
    duration_sec    INT NOT NULL DEFAULT 0 CHECK (duration_sec >= 0 AND duration_sec <= 86400),
    cooldown_sec    INT NOT NULL DEFAULT 300 CHECK (cooldown_sec >= 0 AND cooldown_sec <= 86400),
    target_node_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    webhook_url     TEXT NOT NULL DEFAULT '',
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_alert_rules_ws ON node_alert_rules (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS node_alert_events (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    rule_id       UUID REFERENCES node_alert_rules(id) ON DELETE SET NULL,
    node_id       UUID REFERENCES nodes(id) ON DELETE CASCADE,
    severity      TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('info', 'warning', 'critical')),
    status        TEXT NOT NULL DEFAULT 'firing' CHECK (status IN ('firing', 'resolved')),
    metric        TEXT NOT NULL,
    current_value DOUBLE PRECISION NOT NULL DEFAULT 0,
    threshold     DOUBLE PRECISION NOT NULL DEFAULT 0,
    message       TEXT NOT NULL,
    triggered_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_node_alert_events_ws_time ON node_alert_events (workspace_id, triggered_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_alert_events_firing ON node_alert_events (workspace_id, status) WHERE status = 'firing';

CREATE TABLE IF NOT EXISTS node_audit_logs (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    node_id       UUID REFERENCES nodes(id) ON DELETE SET NULL,
    actor_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    action        TEXT NOT NULL,
    target        TEXT NOT NULL DEFAULT '',
    details       JSONB NOT NULL DEFAULT '{}'::jsonb,
    source_ip     TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_audit_logs_ws_time ON node_audit_logs (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_node_audit_logs_node_time ON node_audit_logs (node_id, created_at DESC);
