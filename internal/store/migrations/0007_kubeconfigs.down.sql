DROP TRIGGER kubeconfigs_notify ON kubeconfigs;
DROP INDEX kubeconfigs_cluster_id_idx;

-- Reverse migration is destructive: the old token model has no cluster binding.
DELETE FROM kubeconfigs;

ALTER TABLE kubeconfigs DROP COLUMN token_enc;
ALTER TABLE kubeconfigs DROP COLUMN cluster_id;
ALTER TABLE kubeconfigs ADD COLUMN revoked boolean NOT NULL DEFAULT false;

CREATE TRIGGER tokens_notify
    AFTER INSERT OR DELETE OR UPDATE OF user_id, token_hash, expires_at, revoked
    ON kubeconfigs
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

ALTER INDEX kubeconfigs_user_id_idx RENAME TO tokens_user_id_idx;
ALTER TABLE kubeconfigs RENAME TO tokens;
