-- Phase 5 InfoFlow Native Integrations & AI: singleton AI settings,
-- issue links to native infrastructure entities, and alert-to-intake routing rules.

CREATE TABLE IF NOT EXISTS ai_settings (
    id                    SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled               BOOLEAN NOT NULL DEFAULT FALSE,
    provider              TEXT NOT NULL DEFAULT 'openai_compatible' CHECK (provider IN (
        'openai_compatible', 'openai', 'anthropic', 'ollama', 'custom'
    )),
    base_url              TEXT NOT NULL DEFAULT '',
    model                 TEXT NOT NULL DEFAULT '',
    api_key_enc           TEXT NOT NULL DEFAULT '',
    temperature           DOUBLE PRECISION NOT NULL DEFAULT 0.3 CHECK (temperature >= 0 AND temperature <= 2),
    max_tokens            INT NOT NULL DEFAULT 2048 CHECK (max_tokens >= 64 AND max_tokens <= 32768),
    timeout_sec           INT NOT NULL DEFAULT 30 CHECK (timeout_sec >= 5 AND timeout_sec <= 180),
    allow_issue_assist    BOOLEAN NOT NULL DEFAULT TRUE,
    allow_page_assist     BOOLEAN NOT NULL DEFAULT TRUE,
    allow_triage_assist   BOOLEAN NOT NULL DEFAULT TRUE,
    allow_standup_summary BOOLEAN NOT NULL DEFAULT TRUE,
    updated_by            UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO ai_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS issue_entity_links (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    issue_id     UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    entity_type  TEXT NOT NULL CHECK (entity_type IN (
        'node', 'printer', 'compute_job', 'compute_bundle',
        'page', 'alert_event', 'task_run'
    )),
    entity_id    UUID NOT NULL,
    label        TEXT NOT NULL DEFAULT '',
    metadata     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_issue_entity_links UNIQUE (issue_id, entity_type, entity_id)
);

CREATE INDEX IF NOT EXISTS idx_issue_entity_links_issue
    ON issue_entity_links (issue_id);
CREATE INDEX IF NOT EXISTS idx_issue_entity_links_ws_entity
    ON issue_entity_links (workspace_id, entity_type, entity_id);
CREATE INDEX IF NOT EXISTS idx_issue_entity_links_proj
    ON issue_entity_links (project_id);

CREATE TABLE IF NOT EXISTS project_alert_routes (
    id                  UUID PRIMARY KEY,
    workspace_id        UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name                TEXT NOT NULL,
    source_type         TEXT NOT NULL CHECK (source_type IN (
        'node_alert', 'printer_fail', 'compute_fail', 'any'
    )),
    severity_filter     TEXT[] NOT NULL DEFAULT '{}',
    node_ids            UUID[] NOT NULL DEFAULT '{}',
    default_priority    TEXT NOT NULL DEFAULT 'high' CHECK (default_priority IN (
        'urgent', 'high', 'medium', 'low', 'none'
    )),
    auto_create_issue   BOOLEAN NOT NULL DEFAULT FALSE,
    default_state_id    UUID NULL REFERENCES states(id) ON DELETE SET NULL,
    default_assignee_id UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    is_enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    cooldown_sec        INT NOT NULL DEFAULT 300 CHECK (cooldown_sec >= 0 AND cooldown_sec <= 86400),
    created_by          UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_project_alert_routes_ws_src
    ON project_alert_routes (workspace_id, source_type)
    WHERE is_enabled = TRUE;
CREATE INDEX IF NOT EXISTS idx_project_alert_routes_proj
    ON project_alert_routes (project_id);
