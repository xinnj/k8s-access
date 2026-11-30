ALTER TABLE clusters
    ADD COLUMN rbac_state text NOT NULL DEFAULT 'Pending'
        CHECK (rbac_state IN ('Pending', 'Applied', 'Degraded')),
    ADD COLUMN rbac_message text NOT NULL DEFAULT '',
    ADD COLUMN rbac_synced_at timestamptz;
