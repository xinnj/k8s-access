CREATE TABLE users (
    id uuid PRIMARY KEY,
    email text NOT NULL,
    display_name text NOT NULL DEFAULT '',
    idp_name text,
    password_hash text,
    enabled boolean NOT NULL DEFAULT true,
    is_admin boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

CREATE TABLE user_identities (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer text NOT NULL,
    subject text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (issuer, subject),
    UNIQUE (user_id)
);

CREATE TABLE groups (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX groups_name_lower_key ON groups (lower(name));

CREATE TABLE group_members (
    id uuid PRIMARY KEY,
    group_id uuid NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (group_id, user_id)
);

CREATE INDEX group_members_user_id_idx ON group_members (user_id);

CREATE TABLE clusters (
    id uuid PRIMARY KEY,
    name text NOT NULL UNIQUE,
    access_mode text NOT NULL CHECK (access_mode IN ('tunnel', 'direct')),
    tunnel_host text,
    tunnel_prefix_enc text,
    tunnel_user text,
    tunnel_password_enc text,
    tunnel_ca_enc text,
    direct_url text,
    direct_ca_enc text,
    tls_server_name text,
    disabled boolean NOT NULL DEFAULT false,
    validation_state text NOT NULL DEFAULT 'Pending'
        CHECK (validation_state IN ('Pending', 'Ready', 'Degraded')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE provisioner_creds (
    cluster_id uuid PRIMARY KEY REFERENCES clusters (id) ON DELETE CASCADE,
    token_enc text NOT NULL,
    ca_enc text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE impersonator_creds (
    cluster_id uuid PRIMARY KEY REFERENCES clusters (id) ON DELETE CASCADE,
    token_enc text NOT NULL,
    ca_enc text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE policies (
    id uuid PRIMARY KEY,
    group_id uuid NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    cluster_id uuid NOT NULL REFERENCES clusters (id) ON DELETE CASCADE,
    profile text NOT NULL CHECK (profile IN ('read', 'write', 'execute', 'cluster-admin')),
    namespaces jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (group_id, cluster_id, profile),
    CHECK (jsonb_typeof(namespaces) = 'array')
);

CREATE INDEX policies_cluster_id_idx ON policies (cluster_id);
CREATE INDEX policies_group_id_idx ON policies (group_id);

CREATE TABLE tokens (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    label text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    revoked boolean NOT NULL DEFAULT false,
    last_used_at timestamptz
);

CREATE INDEX tokens_user_id_idx ON tokens (user_id);

CREATE TABLE sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    auth_method text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX sessions_user_id_idx ON sessions (user_id);

CREATE TABLE audit_events (
    id bigserial PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    actor_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    action text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    ip inet
);

CREATE INDEX audit_events_created_at_idx ON audit_events (created_at DESC);

-- Change notifications are push-based. Status-only columns are deliberately absent from
-- the UPDATE column lists so last-used/last-login writes cannot invalidate caches or wake
-- the reconciler.

CREATE FUNCTION k8s_access_notify_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    payload text;
BEGIN
    payload := TG_TABLE_NAME || ':' || COALESCE(NEW.id::text, OLD.id::text);
    PERFORM pg_notify('k8s_access_changes', payload);
    RETURN COALESCE(NEW, OLD);
END;
$$;

CREATE FUNCTION k8s_access_notify_group_member() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify(
        'k8s_access_changes',
        'group_members:'
            || COALESCE(NEW.user_id::text, OLD.user_id::text)
            || ':'
            || COALESCE(NEW.group_id::text, OLD.group_id::text)
    );
    RETURN COALESCE(NEW, OLD);
END;
$$;

CREATE FUNCTION k8s_access_notify_cluster_creds() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify(
        'k8s_access_changes',
        TG_TABLE_NAME || ':' || COALESCE(NEW.cluster_id::text, OLD.cluster_id::text)
    );
    RETURN COALESCE(NEW, OLD);
END;
$$;

CREATE TRIGGER users_notify
    AFTER INSERT OR DELETE OR UPDATE OF email, display_name, idp_name,
        password_hash, enabled, is_admin
    ON users
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

CREATE TRIGGER groups_notify
    AFTER INSERT OR DELETE OR UPDATE OF name
    ON groups
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

CREATE TRIGGER group_members_notify
    AFTER INSERT OR DELETE
    ON group_members
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_group_member();

CREATE TRIGGER clusters_notify
    AFTER INSERT OR DELETE OR UPDATE OF name, access_mode, tunnel_host,
        tunnel_prefix_enc, tunnel_user, tunnel_password_enc, tunnel_ca_enc,
        direct_url, direct_ca_enc, tls_server_name, disabled
    ON clusters
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

CREATE TRIGGER policies_notify
    AFTER INSERT OR DELETE OR UPDATE OF group_id, cluster_id, profile, namespaces
    ON policies
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

CREATE TRIGGER tokens_notify
    AFTER INSERT OR DELETE OR UPDATE OF user_id, token_hash, expires_at, revoked
    ON tokens
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_change();

CREATE TRIGGER impersonator_creds_notify
    AFTER INSERT OR DELETE OR UPDATE OF token_enc, ca_enc
    ON impersonator_creds
    FOR EACH ROW EXECUTE FUNCTION k8s_access_notify_cluster_creds();
