-- Manage tokens cannot exist under the narrower source list, so they are removed.
DELETE FROM kubeconfigs WHERE source = 'manage';
ALTER TABLE kubeconfigs DROP CONSTRAINT IF EXISTS kubeconfigs_source_check;
ALTER TABLE kubeconfigs ADD CONSTRAINT kubeconfigs_source_check
    CHECK (source IN ('user', 'assistant'));
