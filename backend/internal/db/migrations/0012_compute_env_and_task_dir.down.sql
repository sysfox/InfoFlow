ALTER TABLE compute_jobs
    DROP COLUMN IF EXISTS conda_packages,
    DROP COLUMN IF EXISTS conda_python_version,
    DROP COLUMN IF EXISTS conda_env_mode,
    DROP COLUMN IF EXISTS task_dir;

ALTER TABLE node_workspace_bindings
    DROP COLUMN IF EXISTS allow_shared_conda_env,
    DROP COLUMN IF EXISTS allow_task_conda_env;
