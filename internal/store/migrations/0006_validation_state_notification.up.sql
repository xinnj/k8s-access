-- A Pending -> Ready transition must wake the reconciler and invalidate the
-- gateway's cluster cache. Timestamp-only status writes remain excluded.
DROP TRIGGER IF EXISTS clusters_notify ON clusters;
CREATE TRIGGER clusters_notify
    AFTER INSERT OR DELETE OR UPDATE OF name, access_mode, tunnel_host,
        tunnel_prefix_enc, tunnel_user, tunnel_password_enc, tunnel_ca_enc,
        direct_url, direct_ca_enc, tls_server_name, disabled, validation_state
    ON clusters
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();
