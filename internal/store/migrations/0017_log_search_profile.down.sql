-- Down fails while log-search grants exist; delete those policies first.
ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'cluster-admin'));
