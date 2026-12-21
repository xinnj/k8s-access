-- The local cluster is the cluster where the platform itself is installed. Its
-- credentials come from the chart's ServiceAccounts and projected tokens, not
-- from the bootstrap script, so it has no direct or tunnel connection fields.
ALTER TABLE clusters DROP CONSTRAINT IF EXISTS clusters_access_mode_check;
ALTER TABLE clusters ADD CONSTRAINT clusters_access_mode_check
    CHECK (access_mode IN ('tunnel', 'direct', 'local'));
