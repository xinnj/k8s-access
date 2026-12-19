-- Down fails while skills policies exist; delete those policies first.
DROP TABLE assistant_skill_clusters;
DROP TABLE assistant_skill_files;
DROP TABLE assistant_skills;
ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'cluster-admin'));
