ALTER TABLE clusters
    DROP COLUMN rbac_synced_at,
    DROP COLUMN rbac_message,
    DROP COLUMN rbac_state;
