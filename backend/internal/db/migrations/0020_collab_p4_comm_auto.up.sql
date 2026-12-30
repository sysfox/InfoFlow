-- Phase 4 Communication & Automation: channels, messages, reactions, check-ins,
-- custom fields, automation rules/logs, and git integrations/links.

CREATE TABLE IF NOT EXISTS channels (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    slug         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    is_private   BOOLEAN NOT NULL DEFAULT FALSE,
    is_archived  BOOLEAN NOT NULL DEFAULT FALSE,
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_channels_ws_slug UNIQUE (workspace_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_channels_ws_proj
    ON channels (workspace_id, project_id);

CREATE TABLE IF NOT EXISTS channel_messages (
    id          UUID PRIMARY KEY,
    channel_id  UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    parent_id   UUID NULL REFERENCES channel_messages(id) ON DELETE CASCADE,
    author_id   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    body        TEXT NOT NULL,
    attachments JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_pinned   BOOLEAN NOT NULL DEFAULT FALSE,
    edited_at   TIMESTAMPTZ NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_channel_messages_chan_time
    ON channel_messages (channel_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_channel_messages_parent
    ON channel_messages (parent_id)
    WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_channel_messages_pinned
    ON channel_messages (channel_id)
    WHERE is_pinned = TRUE;

CREATE TABLE IF NOT EXISTS message_reactions (
    message_id UUID NOT NULL REFERENCES channel_messages(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL CHECK (char_length(emoji) > 0 AND char_length(emoji) <= 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (message_id, user_id, emoji)
);

CREATE TABLE IF NOT EXISTS issue_comment_reactions (
    comment_id UUID NOT NULL REFERENCES issue_comments(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL CHECK (char_length(emoji) > 0 AND char_length(emoji) <= 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (comment_id, user_id, emoji)
);

CREATE TABLE IF NOT EXISTS checkins (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id      UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    title           TEXT NOT NULL,
    prompt          TEXT NOT NULL,
    schedule_cron   TEXT NOT NULL DEFAULT '',
    participant_ids UUID[] NOT NULL DEFAULT '{}',
    is_enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_checkins_ws_proj
    ON checkins (workspace_id, project_id);

CREATE TABLE IF NOT EXISTS checkin_responses (
    id            UUID PRIMARY KEY,
    checkin_id    UUID NOT NULL REFERENCES checkins(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    response_date DATE NOT NULL DEFAULT CURRENT_DATE,
    body          TEXT NOT NULL,
    mood          TEXT NOT NULL DEFAULT '' CHECK (mood IN (
        '', 'great', 'good', 'okay', 'blocked', 'stressed'
    )),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_checkin_responses_user_date UNIQUE (checkin_id, user_id, response_date)
);

CREATE INDEX IF NOT EXISTS idx_checkin_responses_checkin_date
    ON checkin_responses (checkin_id, response_date DESC);

CREATE TABLE IF NOT EXISTS custom_field_defs (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    field_key    TEXT NOT NULL,
    field_type   TEXT NOT NULL CHECK (field_type IN (
        'text', 'number', 'date', 'select', 'multi_select', 'checkbox', 'url', 'user'
    )),
    options      JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_required  BOOLEAN NOT NULL DEFAULT FALSE,
    position     TEXT NOT NULL DEFAULT 'a0',
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_custom_field_defs_proj_key UNIQUE (project_id, field_key)
);

CREATE INDEX IF NOT EXISTS idx_custom_field_defs_proj_pos
    ON custom_field_defs (project_id, position);

CREATE TABLE IF NOT EXISTS custom_field_values (
    issue_id   UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    field_id   UUID NOT NULL REFERENCES custom_field_defs(id) ON DELETE CASCADE,
    value      JSONB NOT NULL DEFAULT 'null'::jsonb,
    updated_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (issue_id, field_id)
);

CREATE INDEX IF NOT EXISTS idx_custom_field_values_field
    ON custom_field_values (field_id);

CREATE TABLE IF NOT EXISTS automation_rules (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id    UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    trigger_event TEXT NOT NULL CHECK (trigger_event IN (
        'issue.created', 'issue.updated', 'issue.state_changed',
        'issue.assigned', 'issue.commented', 'intake.created',
        'cycle.completed', 'schedule'
    )),
    conditions    JSONB NOT NULL DEFAULT '[]'::jsonb,
    actions       JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    run_count     BIGINT NOT NULL DEFAULT 0 CHECK (run_count >= 0),
    last_run_at   TIMESTAMPTZ NULL,
    created_by    UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_automation_rules_dispatch
    ON automation_rules (workspace_id, project_id, trigger_event)
    WHERE is_enabled = TRUE;

CREATE TABLE IF NOT EXISTS automation_logs (
    id            UUID PRIMARY KEY,
    rule_id       UUID NOT NULL REFERENCES automation_rules(id) ON DELETE CASCADE,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    issue_id      UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    trigger_event TEXT NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('succeeded', 'skipped', 'failed')),
    summary       TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    duration_ms   INT NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    executed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_automation_logs_rule_time
    ON automation_logs (rule_id, executed_at DESC);
CREATE INDEX IF NOT EXISTS idx_automation_logs_ws_time
    ON automation_logs (workspace_id, executed_at DESC);

CREATE TABLE IF NOT EXISTS git_integrations (
    id                      UUID PRIMARY KEY,
    workspace_id            UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id              UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    provider                TEXT NOT NULL CHECK (provider IN ('github', 'gitlab', 'gitea', 'generic')),
    repo_full_name          TEXT NOT NULL,
    webhook_secret_enc      TEXT NOT NULL DEFAULT '',
    webhook_token_hash      TEXT NOT NULL UNIQUE,
    is_enabled              BOOLEAN NOT NULL DEFAULT TRUE,
    auto_link_issues        BOOLEAN NOT NULL DEFAULT TRUE,
    auto_transition_state_id UUID NULL REFERENCES states(id) ON DELETE SET NULL,
    created_by              UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_git_integrations_proj
    ON git_integrations (project_id);
CREATE INDEX IF NOT EXISTS idx_git_integrations_ws
    ON git_integrations (workspace_id);

CREATE TABLE IF NOT EXISTS issue_git_links (
    id             UUID PRIMARY KEY,
    workspace_id   UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    issue_id       UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    integration_id UUID NULL REFERENCES git_integrations(id) ON DELETE SET NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('commit', 'branch', 'pr', 'mr')),
    ref_id         TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    url            TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT '',
    author_name    TEXT NOT NULL DEFAULT '',
    metadata       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_issue_git_links_issue_kind_ref UNIQUE (issue_id, kind, ref_id)
);

CREATE INDEX IF NOT EXISTS idx_issue_git_links_issue_time
    ON issue_git_links (issue_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_issue_git_links_integration
    ON issue_git_links (integration_id)
    WHERE integration_id IS NOT NULL;
