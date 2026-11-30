CREATE OR REPLACE FUNCTION k8s_access_notify_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    payload text;
BEGIN
    payload := TG_TABLE_NAME || ':' || COALESCE(NEW.id::text, OLD.id::text);
    PERFORM pg_notify('k8s_access_changes', payload);
    RETURN COALESCE(NEW, OLD);
END;
$$;

CREATE OR REPLACE FUNCTION k8s_access_notify_group_member() RETURNS trigger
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

CREATE OR REPLACE FUNCTION k8s_access_notify_cluster_creds() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify(
        'k8s_access_changes',
        TG_TABLE_NAME || ':' || COALESCE(NEW.cluster_id::text, OLD.cluster_id::text)
    );
    RETURN COALESCE(NEW, OLD);
END;
$$;
