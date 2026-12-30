-- Rollback Phase 1 Collaboration Core schema.

DROP INDEX IF EXISTS idx_issue_comments_parent;

ALTER TABLE issue_comments
    DROP COLUMN IF EXISTS parent_id;

DROP TABLE IF EXISTS issue_checklists CASCADE;
DROP TABLE IF EXISTS saved_views CASCADE;
DROP TABLE IF EXISTS issue_intake CASCADE;
DROP TABLE IF EXISTS project_intake_forms CASCADE;
DROP TABLE IF EXISTS issue_relations CASCADE;
DROP TABLE IF EXISTS issue_watchers CASCADE;
DROP TABLE IF EXISTS notifications CASCADE;
