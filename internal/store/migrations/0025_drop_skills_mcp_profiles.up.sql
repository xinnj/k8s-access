-- The skills and mcp profiles are console-only grants that gave access to capabilities
-- which now follow the normal AI access controls. Remove the grants and the profile
-- values from the policy constraint.
DELETE FROM policies WHERE profile IN ('skills', 'mcp');

ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'cluster-admin'));
