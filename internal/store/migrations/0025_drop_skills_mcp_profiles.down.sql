-- The deleted policy rows cannot be restored by a down migration; only the constraint
-- values are put back so an older binary can still run.
ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'skills', 'mcp', 'cluster-admin'));
