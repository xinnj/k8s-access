CREATE TABLE retention_settings (
    id smallint PRIMARY KEY CHECK (id = 1),
    audit_days integer NOT NULL DEFAULT 30 CHECK (audit_days >= 0),
    conversation_limit integer NOT NULL DEFAULT 20 CHECK (conversation_limit >= 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO retention_settings (id) VALUES (1);
