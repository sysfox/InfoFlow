ALTER TABLE compute_jobs
    ADD COLUMN IF NOT EXISTS conda_torch_gpu TEXT NOT NULL DEFAULT '';
