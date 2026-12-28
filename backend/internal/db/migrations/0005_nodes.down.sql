-- Rollback sub-node management tables in reverse dependency order.

DROP TABLE IF EXISTS node_audit_logs;
DROP TABLE IF EXISTS node_alert_events;
DROP TABLE IF EXISTS node_alert_rules;
DROP TABLE IF EXISTS node_monitor_results;
DROP TABLE IF EXISTS node_monitors;
DROP TABLE IF EXISTS node_task_runs;
DROP TABLE IF EXISTS node_tasks;
DROP TABLE IF EXISTS node_metrics;
DROP TABLE IF EXISTS nodes;
DROP TABLE IF EXISTS node_auth_codes;
DROP TABLE IF EXISTS node_releases;
