-- Rollback Phase 4 Communication & Automation schema.

DROP TABLE IF EXISTS issue_git_links CASCADE;
DROP TABLE IF EXISTS git_integrations CASCADE;
DROP TABLE IF EXISTS automation_logs CASCADE;
DROP TABLE IF EXISTS automation_rules CASCADE;
DROP TABLE IF EXISTS custom_field_values CASCADE;
DROP TABLE IF EXISTS custom_field_defs CASCADE;
DROP TABLE IF EXISTS checkin_responses CASCADE;
DROP TABLE IF EXISTS checkins CASCADE;
DROP TABLE IF EXISTS issue_comment_reactions CASCADE;
DROP TABLE IF EXISTS message_reactions CASCADE;
DROP TABLE IF EXISTS channel_messages CASCADE;
DROP TABLE IF EXISTS channels CASCADE;
