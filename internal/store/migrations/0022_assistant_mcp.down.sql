-- Down fails while mcp policies exist; delete those policies first.
DROP TABLE assistant_mcp_calls;
DROP TABLE assistant_mcp_server_clusters;
DROP TABLE assistant_mcp_servers;
ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'skills', 'cluster-admin'));
