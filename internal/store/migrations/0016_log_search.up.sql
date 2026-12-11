CREATE TABLE log_sources (
    cluster_id uuid PRIMARY KEY REFERENCES clusters (id) ON DELETE CASCADE,
    kind text NOT NULL DEFAULT 'elasticsearch' CHECK (kind IN ('elasticsearch')),
    access_mode text NOT NULL DEFAULT 'api_proxy' CHECK (access_mode IN ('api_proxy', 'direct')),
    url text NOT NULL DEFAULT '',
    index_pattern text NOT NULL DEFAULT 'logstash-*',
    auth_type text NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'basic', 'api_key')),
    username text NOT NULL DEFAULT '',
    secret_enc text NOT NULL DEFAULT '',
    ca_pem text NOT NULL DEFAULT '',
    field_map jsonb NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE assistant_log_searches (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    message_id uuid REFERENCES assistant_messages (id) ON DELETE SET NULL,
    tool_call_id text NOT NULL DEFAULT '',
    query jsonb NOT NULL,
    summary text NOT NULL,
    mode text NOT NULL CHECK (mode IN ('sample', 'count')),
    status text NOT NULL CHECK (status IN ('running', 'finished', 'failed', 'interrupted')),
    total_hits bigint,
    returned_hits integer,
    truncated boolean NOT NULL DEFAULT false,
    output text NOT NULL DEFAULT '',
    output_bytes bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX assistant_log_searches_conversation_idx
    ON assistant_log_searches (conversation_id, created_at);
CREATE INDEX assistant_log_searches_tool_call_idx
    ON assistant_log_searches (tool_call_id);
