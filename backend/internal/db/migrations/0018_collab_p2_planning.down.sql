-- Rollback Phase 2 Planning & Delivery schema.

ALTER TABLE cycles
    DROP COLUMN IF EXISTS completed_snapshot,
    DROP COLUMN IF EXISTS auto_rollover;

DROP TABLE IF EXISTS cycle_snapshots CASCADE;
DROP TABLE IF EXISTS planner_blocks CASCADE;
DROP TABLE IF EXISTS issue_time_logs CASCADE;
DROP TABLE IF EXISTS hill_chart_dots CASCADE;
DROP TABLE IF EXISTS project_updates CASCADE;
DROP TABLE IF EXISTS key_results CASCADE;
DROP TABLE IF EXISTS objectives CASCADE;
DROP TABLE IF EXISTS milestones CASCADE;
DROP TABLE IF EXISTS initiative_projects CASCADE;
DROP TABLE IF EXISTS initiatives CASCADE;
