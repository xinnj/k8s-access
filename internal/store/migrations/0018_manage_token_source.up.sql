-- Manage tokens are short-lived kubeconfigs the portal mints for the Headlamp
-- proxy. Like assistant tokens they are internal and never listed to the user.
ALTER TABLE kubeconfigs DROP CONSTRAINT IF EXISTS kubeconfigs_source_check;
ALTER TABLE kubeconfigs ADD CONSTRAINT kubeconfigs_source_check
    CHECK (source IN ('user', 'assistant', 'manage'));
