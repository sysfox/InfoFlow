ALTER TABLE compute_jobs
    ADD COLUMN IF NOT EXISTS conda_pip_packages JSONB NOT NULL DEFAULT '[]'::jsonb;
