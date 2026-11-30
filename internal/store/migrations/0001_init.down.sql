DROP TRIGGER IF EXISTS impersonator_creds_notify ON impersonator_creds;
DROP TRIGGER IF EXISTS tokens_notify ON tokens;
DROP TRIGGER IF EXISTS policies_notify ON policies;
DROP TRIGGER IF EXISTS clusters_notify ON clusters;
DROP TRIGGER IF EXISTS group_members_notify ON group_members;
DROP TRIGGER IF EXISTS groups_notify ON groups;
DROP TRIGGER IF EXISTS users_notify ON users;

DROP FUNCTION IF EXISTS k8s_access_notify_cluster_creds();
DROP FUNCTION IF EXISTS k8s_access_notify_group_member();
DROP FUNCTION IF EXISTS k8s_access_notify_change();

DROP TABLE IF EXISTS audit_events;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS tokens;
DROP TABLE IF EXISTS policies;
DROP TABLE IF EXISTS impersonator_creds;
DROP TABLE IF EXISTS provisioner_creds;
DROP TABLE IF EXISTS clusters;
DROP TABLE IF EXISTS group_members;
DROP TABLE IF EXISTS groups;
DROP TABLE IF EXISTS user_identities;
DROP TABLE IF EXISTS users;
