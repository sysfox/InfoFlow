-- Phase 1 Collaboration Core: notifications (inbox), issue watchers, issue relations,
-- project intake forms, issue intake queue, saved views, issue checklists, and threaded comments.

CREATE TABLE IF NOT EXISTS notifications (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id    UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    actor_id      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    kind          TEXT NOT NULL CHECK (kind IN (
        'mention', 'assigned', 'comment', 'reply',
        'state_changed', 'intake_new', 'intake_updated',
        'watcher', 'system'
    )),
    entity_type   TEXT NOT NULL CHECK (entity_type IN (
        'issue', 'page', 'cycle', 'module',
        'intake', 'channel', 'checkin'
    )),
    entity_id     UUID NULL,
    title         TEXT NOT NULL,
    body          TEXT NOT NULL DEFAULT '',
    url           TEXT NOT NULL DEFAULT '',
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_read       BOOLEAN NOT NULL DEFAULT FALSE,
    read_at       TIMESTAMPTZ NULL,
    is_archived   BOOLEAN NOT NULL DEFAULT FALSE,
    snoozed_until TIMESTAMPTZ NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_notifications_user_ws_state
    ON notifications (user_id, workspace_id, is_read, is_archived, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_snoozed
    ON notifications (snoozed_until)
    WHERE snoozed_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notifications_project
    ON notifications (project_id)
    WHERE project_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notifications_actor
    ON notifications (actor_id)
    WHERE actor_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS issue_watchers (
    issue_id   UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (issue_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_issue_watchers_user
    ON issue_watchers (user_id);

CREATE TABLE IF NOT EXISTS issue_relations (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id      UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source_issue_id UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    target_issue_id UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    relation_type   TEXT NOT NULL CHECK (relation_type IN (
        'blocks', 'blocked_by', 'relates_to', 'duplicate_of'
    )),
    created_by      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_issue_relations_not_self CHECK (source_issue_id <> target_issue_id),
    CONSTRAINT uq_issue_relations_src_tgt_type UNIQUE (source_issue_id, target_issue_id, relation_type)
);

CREATE INDEX IF NOT EXISTS idx_issue_relations_source
    ON issue_relations (source_issue_id);
CREATE INDEX IF NOT EXISTS idx_issue_relations_target
    ON issue_relations (target_issue_id);
CREATE INDEX IF NOT EXISTS idx_issue_relations_ws
    ON issue_relations (workspace_id);
CREATE INDEX IF NOT EXISTS idx_issue_relations_proj
    ON issue_relations (project_id);

CREATE TABLE IF NOT EXISTS project_intake_forms (
    id                UUID PRIMARY KEY,
    workspace_id      UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id        UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    token_hash        TEXT NOT NULL UNIQUE,
    is_enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    default_state_id  UUID NULL REFERENCES states(id) ON DELETE SET NULL,
    default_priority  TEXT NOT NULL DEFAULT 'none' CHECK (default_priority IN (
        'urgent', 'high', 'medium', 'low', 'none'
    )),
    default_label_ids UUID[] NOT NULL DEFAULT '{}',
    created_by        UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_project_intake_forms_proj
    ON project_intake_forms (project_id);
CREATE INDEX IF NOT EXISTS idx_project_intake_forms_ws
    ON project_intake_forms (workspace_id);

CREATE TABLE IF NOT EXISTS issue_intake (
    id                    UUID PRIMARY KEY,
    workspace_id          UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id            UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    form_id               UUID NULL REFERENCES project_intake_forms(id) ON DELETE SET NULL,
    source                TEXT NOT NULL DEFAULT 'manual' CHECK (source IN (
        'manual', 'form', 'webhook', 'node_alert', 'printer_fail', 'compute_fail'
    )),
    status                TEXT NOT NULL DEFAULT 'pending' CHECK (status IN (
        'pending', 'accepted', 'declined', 'duplicate', 'snoozed'
    )),
    title                 TEXT NOT NULL,
    description           TEXT NOT NULL DEFAULT '',
    priority              TEXT NOT NULL DEFAULT 'none' CHECK (priority IN (
        'urgent', 'high', 'medium', 'low', 'none'
    )),
    reporter_id           UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    reporter_name         TEXT NOT NULL DEFAULT '',
    reporter_email        TEXT NOT NULL DEFAULT '',
    issue_id              UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    duplicate_of_issue_id UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    snoozed_until         TIMESTAMPTZ NULL,
    reviewed_by           UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at           TIMESTAMPTZ NULL,
    metadata              JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_issue_intake_proj_status
    ON issue_intake (project_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_issue_intake_ws_status
    ON issue_intake (workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_issue_intake_form
    ON issue_intake (form_id)
    WHERE form_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_issue_intake_issue
    ON issue_intake (issue_id)
    WHERE issue_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_issue_intake_snoozed
    ON issue_intake (snoozed_until)
    WHERE snoozed_until IS NOT NULL AND status = 'snoozed';

CREATE TABLE IF NOT EXISTS saved_views (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    owner_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    view_type    TEXT NOT NULL DEFAULT 'list' CHECK (view_type IN (
        'board', 'list', 'table', 'timeline', 'calendar', 'gallery'
    )),
    filters      JSONB NOT NULL DEFAULT '{}'::jsonb,
    sort         JSONB NOT NULL DEFAULT '{}'::jsonb,
    display      JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_shared    BOOLEAN NOT NULL DEFAULT FALSE,
    is_favorite  BOOLEAN NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_saved_views_ws_proj_owner
    ON saved_views (workspace_id, project_id, owner_id);
CREATE INDEX IF NOT EXISTS idx_saved_views_owner
    ON saved_views (owner_id);

CREATE TABLE IF NOT EXISTS issue_checklists (
    id           UUID PRIMARY KEY,
    issue_id     UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    is_done      BOOLEAN NOT NULL DEFAULT FALSE,
    position     TEXT NOT NULL,
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    completed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    completed_at TIMESTAMPTZ NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_issue_checklists_issue_pos
    ON issue_checklists (issue_id, position);

ALTER TABLE issue_comments
    ADD COLUMN IF NOT EXISTS parent_id UUID NULL REFERENCES issue_comments(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_issue_comments_parent
    ON issue_comments (parent_id)
    WHERE parent_id IS NOT NULL;
