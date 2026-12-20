ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'skills', 'mcp', 'cluster-admin'));

CREATE TABLE assistant_mcp_servers (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    url text NOT NULL,
    headers_enc text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    is_global boolean NOT NULL DEFAULT false,
    auto_run boolean NOT NULL DEFAULT false,
    tools jsonb NOT NULL DEFAULT '[]'::jsonb,
    tools_fetched_at timestamptz,
    created_by uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX assistant_mcp_servers_name_idx ON assistant_mcp_servers (name);

CREATE TABLE assistant_mcp_server_clusters (
    server_id uuid NOT NULL REFERENCES assistant_mcp_servers (id) ON DELETE CASCADE,
    cluster_id uuid NOT NULL REFERENCES clusters (id) ON DELETE CASCADE,
    included boolean NOT NULL,
    PRIMARY KEY (server_id, cluster_id)
);
CREATE INDEX assistant_mcp_server_clusters_cluster_idx
    ON assistant_mcp_server_clusters (cluster_id);

CREATE TABLE assistant_mcp_calls (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    message_id uuid REFERENCES assistant_messages (id) ON DELETE SET NULL,
    tool_call_id text NOT NULL DEFAULT '',
    server_name text NOT NULL,
    tool_name text NOT NULL,
    arguments jsonb NOT NULL DEFAULT '{}'::jsonb,
    auto_run boolean NOT NULL DEFAULT false,
    status text NOT NULL CHECK (status IN
        ('awaiting_confirmation', 'running', 'finished', 'failed', 'denied', 'interrupted')),
    is_error boolean NOT NULL DEFAULT false,
    output text NOT NULL DEFAULT '',
    output_bytes bigint NOT NULL DEFAULT 0,
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz
);
CREATE INDEX assistant_mcp_calls_conversation_idx
    ON assistant_mcp_calls (conversation_id, created_at);
CREATE INDEX assistant_mcp_calls_tool_call_idx
    ON assistant_mcp_calls (tool_call_id);
