ALTER TABLE tokens RENAME TO kubeconfigs;
ALTER INDEX tokens_user_id_idx RENAME TO kubeconfigs_user_id_idx;

DROP TRIGGER tokens_notify ON kubeconfigs;

ALTER TABLE kubeconfigs ADD COLUMN cluster_id uuid REFERENCES clusters (id) ON DELETE CASCADE;
ALTER TABLE kubeconfigs ADD COLUMN token_enc text;
ALTER TABLE kubeconfigs DROP COLUMN revoked;

-- M9 changed the model: every kubeconfig belongs to one cluster. This migration is
-- pre-production, so old user-wide token rows cannot be mapped and are discarded.
DELETE FROM kubeconfigs;

ALTER TABLE kubeconfigs ALTER COLUMN cluster_id SET NOT NULL;
ALTER TABLE kubeconfigs ALTER COLUMN token_enc SET NOT NULL;

CREATE INDEX kubeconfigs_cluster_id_idx ON kubeconfigs (cluster_id);

CREATE TRIGGER kubeconfigs_notify
    AFTER INSERT OR DELETE OR UPDATE OF user_id, cluster_id, token_hash, expires_at
    ON kubeconfigs
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();
