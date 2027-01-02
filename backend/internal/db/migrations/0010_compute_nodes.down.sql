-- Rollback compute nodes tables and node kind schema extensions.

DROP TABLE IF EXISTS compute_jobs;
DROP TABLE IF EXISTS compute_bundles;
DROP TABLE IF EXISTS compute_node_members;
DROP TABLE IF EXISTS node_workspace_bindings;

ALTER TABLE node_metrics
    DROP COLUMN IF EXISTS gpu_mem_percent,
    DROP COLUMN IF EXISTS gpu_percent;

-- Compute-agent / Windows releases cannot exist in the pre-0010 schema and may share a
-- (version, os, arch) tuple with a gateway release; drop them so restoring the narrower
-- UNIQUE (version, os, arch) cannot fail with 23505.
DELETE FROM node_releases WHERE agent_kind <> 'gateway' OR os <> 'linux';

DROP INDEX IF EXISTS idx_node_releases_latest;

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_agent_kind_version_os_arch_key;

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_version_os_arch_key;

ALTER TABLE node_releases
    ADD CONSTRAINT node_releases_version_os_arch_key UNIQUE (version, os, arch);

CREATE INDEX IF NOT EXISTS idx_node_releases_latest
    ON node_releases (os, arch, is_latest, created_at DESC);

ALTER TABLE node_releases
    DROP CONSTRAINT IF EXISTS node_releases_os_check;

ALTER TABLE node_releases
    DROP COLUMN IF EXISTS agent_kind;

ALTER TABLE node_auth_codes
    DROP COLUMN IF EXISTS node_kind;

ALTER TABLE nodes
    DROP COLUMN IF EXISTS compute_capabilities,
    DROP COLUMN IF EXISTS compute_config,
    DROP COLUMN IF EXISTS node_kind;
