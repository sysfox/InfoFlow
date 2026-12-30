-- Phase 3 Docs & Knowledge: page backlinks, inline comments, reactions,
-- version history, templates, public read-only shares, and whiteboards.

CREATE TABLE IF NOT EXISTS page_links (
    id             UUID PRIMARY KEY,
    workspace_id   UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    source_page_id UUID NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    target_type    TEXT NOT NULL CHECK (target_type IN (
        'page', 'issue', 'cycle', 'module', 'node', 'printer', 'compute_job'
    )),
    target_id      UUID NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_page_links_src_tgt UNIQUE (source_page_id, target_type, target_id)
);

CREATE INDEX IF NOT EXISTS idx_page_links_ws_target
    ON page_links (workspace_id, target_type, target_id);
CREATE INDEX IF NOT EXISTS idx_page_links_source
    ON page_links (source_page_id);

CREATE TABLE IF NOT EXISTS page_comments (
    id          UUID PRIMARY KEY,
    page_id     UUID NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    parent_id   UUID NULL REFERENCES page_comments(id) ON DELETE CASCADE,
    author_id   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    anchor_text TEXT NOT NULL DEFAULT '',
    anchor_meta JSONB NOT NULL DEFAULT '{}'::jsonb,
    body        TEXT NOT NULL,
    is_resolved BOOLEAN NOT NULL DEFAULT FALSE,
    resolved_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    resolved_at TIMESTAMPTZ NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_page_comments_page_state
    ON page_comments (page_id, is_resolved, created_at);
CREATE INDEX IF NOT EXISTS idx_page_comments_parent
    ON page_comments (parent_id)
    WHERE parent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS page_reactions (
    page_id    UUID NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL CHECK (char_length(emoji) > 0 AND char_length(emoji) <= 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (page_id, user_id, emoji)
);

CREATE TABLE IF NOT EXISTS page_versions (
    id             UUID PRIMARY KEY,
    page_id        UUID NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    version_number INT NOT NULL CHECK (version_number >= 1),
    title          TEXT NOT NULL,
    content        TEXT NOT NULL DEFAULT '',
    edited_by      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_page_versions_page_num UNIQUE (page_id, version_number)
);

CREATE INDEX IF NOT EXISTS idx_page_versions_page_time
    ON page_versions (page_id, created_at DESC);

CREATE TABLE IF NOT EXISTS page_templates (
    id               UUID PRIMARY KEY,
    workspace_id     UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id       UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    description      TEXT NOT NULL DEFAULT '',
    category         TEXT NOT NULL DEFAULT 'general',
    icon             TEXT NOT NULL DEFAULT 'file-text',
    title_template   TEXT NOT NULL DEFAULT '',
    content_template TEXT NOT NULL DEFAULT '',
    is_global        BOOLEAN NOT NULL DEFAULT FALSE,
    created_by       UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_page_templates_ws_proj
    ON page_templates (workspace_id, project_id);

CREATE TABLE IF NOT EXISTS page_shares (
    id           UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id      UUID NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    permission   TEXT NOT NULL DEFAULT 'view' CHECK (permission IN ('view')),
    is_enabled   BOOLEAN NOT NULL DEFAULT TRUE,
    expires_at   TIMESTAMPTZ NULL,
    created_by   UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_page_shares_page
    ON page_shares (page_id);

CREATE TABLE IF NOT EXISTS whiteboards (
    id            UUID PRIMARY KEY,
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id    UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    page_id       UUID NULL REFERENCES pages(id) ON DELETE SET NULL,
    title         TEXT NOT NULL,
    scene         JSONB NOT NULL DEFAULT '{}'::jsonb,
    thumbnail_url TEXT NOT NULL DEFAULT '',
    created_by    UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_by    UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_whiteboards_ws_proj
    ON whiteboards (workspace_id, project_id);
CREATE INDEX IF NOT EXISTS idx_whiteboards_page
    ON whiteboards (page_id)
    WHERE page_id IS NOT NULL;
