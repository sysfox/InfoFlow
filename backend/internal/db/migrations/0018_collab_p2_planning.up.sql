-- Phase 2 Planning & Delivery: initiatives, milestones, OKRs (objectives/key_results),
-- project updates, hill chart dots, issue time logs, planner blocks, cycle snapshots,
-- and cycle rollover columns.

CREATE TABLE IF NOT EXISTS initiatives (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    color        TEXT NOT NULL DEFAULT '#3f76ff',
    status       TEXT NOT NULL DEFAULT 'planned' CHECK (status IN (
        'planned', 'in_progress', 'at_risk', 'completed', 'cancelled'
    )),
    lead_id      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    start_date   DATE NULL,
    target_date  DATE NULL,
    position     TEXT NOT NULL DEFAULT 'a0',
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_initiatives_ws_status
    ON initiatives (workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_initiatives_lead
    ON initiatives (lead_id)
    WHERE lead_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS initiative_projects (
    initiative_id UUID NOT NULL REFERENCES initiatives(id) ON DELETE CASCADE,
    project_id    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    added_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (initiative_id, project_id)
);

CREATE INDEX IF NOT EXISTS idx_initiative_projects_proj
    ON initiative_projects (project_id);

CREATE TABLE IF NOT EXISTS milestones (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'achieved', 'missed')),
    target_date  DATE NULL,
    completed_at TIMESTAMPTZ NULL,
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_milestones_proj_target
    ON milestones (project_id, target_date);
CREATE INDEX IF NOT EXISTS idx_milestones_ws
    ON milestones (workspace_id);

CREATE TABLE IF NOT EXISTS objectives (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id    UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    initiative_id UUID NULL REFERENCES initiatives(id) ON DELETE SET NULL,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    owner_id      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    period        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'on_track' CHECK (status IN (
        'on_track', 'at_risk', 'behind', 'completed', 'cancelled'
    )),
    progress      NUMERIC(5,2) NOT NULL DEFAULT 0 CHECK (progress >= 0 AND progress <= 100),
    created_by    UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_objectives_ws_proj
    ON objectives (workspace_id, project_id);
CREATE INDEX IF NOT EXISTS idx_objectives_initiative
    ON objectives (initiative_id)
    WHERE initiative_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_objectives_owner
    ON objectives (owner_id)
    WHERE owner_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS key_results (
    id                UUID PRIMARY KEY,
    objective_id      UUID NOT NULL REFERENCES objectives(id) ON DELETE CASCADE,
    title             TEXT NOT NULL,
    metric_type       TEXT NOT NULL DEFAULT 'number' CHECK (metric_type IN (
        'number', 'percentage', 'currency', 'boolean'
    )),
    start_value       DOUBLE PRECISION NOT NULL DEFAULT 0,
    current_value     DOUBLE PRECISION NOT NULL DEFAULT 0,
    target_value      DOUBLE PRECISION NOT NULL DEFAULT 100,
    unit              TEXT NOT NULL DEFAULT '',
    linked_issue_id   UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    linked_project_id UUID NULL REFERENCES projects(id) ON DELETE SET NULL,
    owner_id          UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_key_results_objective
    ON key_results (objective_id);
CREATE INDEX IF NOT EXISTS idx_key_results_linked_issue
    ON key_results (linked_issue_id)
    WHERE linked_issue_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS project_updates (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    author_id    UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    health       TEXT NOT NULL DEFAULT 'on_track' CHECK (health IN (
        'on_track', 'at_risk', 'off_track'
    )),
    title        TEXT NOT NULL DEFAULT '',
    body         TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_project_updates_proj_time
    ON project_updates (project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_project_updates_ws_time
    ON project_updates (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS hill_chart_dots (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    cycle_id     UUID NULL REFERENCES cycles(id) ON DELETE CASCADE,
    module_id    UUID NULL REFERENCES modules(id) ON DELETE CASCADE,
    issue_id     UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    label        TEXT NOT NULL,
    color        TEXT NOT NULL DEFAULT '#3f76ff',
    position_pct INT NOT NULL DEFAULT 0 CHECK (position_pct >= 0 AND position_pct <= 100),
    note         TEXT NOT NULL DEFAULT '',
    updated_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_hill_chart_dots_proj_cycle
    ON hill_chart_dots (project_id, cycle_id);
CREATE INDEX IF NOT EXISTS idx_hill_chart_dots_module
    ON hill_chart_dots (module_id)
    WHERE module_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS issue_time_logs (
    id               UUID PRIMARY KEY,
    workspace_id     UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id       UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    issue_id         UUID NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    user_id          UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    duration_minutes INT NOT NULL CHECK (duration_minutes > 0 AND duration_minutes <= 14400),
    logged_date      DATE NOT NULL DEFAULT CURRENT_DATE,
    note             TEXT NOT NULL DEFAULT '',
    is_billable      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_issue_time_logs_issue_date
    ON issue_time_logs (issue_id, logged_date DESC);
CREATE INDEX IF NOT EXISTS idx_issue_time_logs_ws_user_date
    ON issue_time_logs (workspace_id, user_id, logged_date DESC);
CREATE INDEX IF NOT EXISTS idx_issue_time_logs_proj_date
    ON issue_time_logs (project_id, logged_date DESC);

CREATE TABLE IF NOT EXISTS planner_blocks (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    issue_id     UUID NULL REFERENCES issues(id) ON DELETE SET NULL,
    title        TEXT NOT NULL,
    start_at     TIMESTAMPTZ NOT NULL,
    end_at       TIMESTAMPTZ NOT NULL,
    color        TEXT NOT NULL DEFAULT '#3f76ff',
    note         TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_planner_blocks_time_range CHECK (end_at > start_at)
);

CREATE INDEX IF NOT EXISTS idx_planner_blocks_user_ws_start
    ON planner_blocks (user_id, workspace_id, start_at);
CREATE INDEX IF NOT EXISTS idx_planner_blocks_issue
    ON planner_blocks (issue_id)
    WHERE issue_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS cycle_snapshots (
    id               UUID PRIMARY KEY,
    cycle_id         UUID NOT NULL REFERENCES cycles(id) ON DELETE CASCADE,
    snapshot_date    DATE NOT NULL,
    total_issues     INT NOT NULL DEFAULT 0 CHECK (total_issues >= 0),
    completed_issues INT NOT NULL DEFAULT 0 CHECK (completed_issues >= 0),
    cancelled_issues INT NOT NULL DEFAULT 0 CHECK (cancelled_issues >= 0),
    started_issues   INT NOT NULL DEFAULT 0 CHECK (started_issues >= 0),
    total_points     INT NOT NULL DEFAULT 0 CHECK (total_points >= 0),
    completed_points INT NOT NULL DEFAULT 0 CHECK (completed_points >= 0),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_cycle_snapshots_cycle_date UNIQUE (cycle_id, snapshot_date)
);

ALTER TABLE cycles
    ADD COLUMN IF NOT EXISTS auto_rollover BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS completed_snapshot JSONB NOT NULL DEFAULT '{}'::jsonb;
