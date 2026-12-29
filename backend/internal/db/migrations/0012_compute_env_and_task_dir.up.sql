ALTER TABLE node_workspace_bindings
    ADD COLUMN IF NOT EXISTS allow_task_conda_env BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS allow_shared_conda_env BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE compute_jobs
    ADD COLUMN IF NOT EXISTS task_dir TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS conda_env_mode TEXT NOT NULL DEFAULT 'existing' CHECK (conda_env_mode IN ('existing', 'per_task')),
    ADD COLUMN IF NOT EXISTS conda_python_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS conda_packages JSONB NOT NULL DEFAULT '[]'::jsonb;
