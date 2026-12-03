ALTER TABLE kubeconfigs ADD COLUMN source text NOT NULL DEFAULT 'user'
    CHECK (source IN ('user', 'assistant'));
CREATE INDEX kubeconfigs_source_idx ON kubeconfigs (source, cluster_id);

CREATE TABLE llm_settings (
    id smallint PRIMARY KEY CHECK (id = 1),
    provider text NOT NULL CHECK (provider IN ('anthropic', 'openai')),
    base_url text NOT NULL,
    model text NOT NULL,
    api_key_enc text NOT NULL,
    max_output_tokens integer NOT NULL DEFAULT 4096,
    timeout_seconds integer NOT NULL DEFAULT 120,
    enabled boolean NOT NULL DEFAULT true,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE assistant_conversations (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    cluster_id uuid NOT NULL REFERENCES clusters (id) ON DELETE CASCADE,
    title text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'archived')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_activity_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX assistant_conversations_user_idx
    ON assistant_conversations (user_id, last_activity_at DESC);

CREATE TABLE assistant_messages (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('user', 'assistant', 'system', 'tool')),
    content jsonb NOT NULL,
    seq bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (conversation_id, seq)
);

CREATE TABLE assistant_tool_runs (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    message_id uuid REFERENCES assistant_messages (id) ON DELETE SET NULL,
    tool_call_id text NOT NULL DEFAULT '',
    command text NOT NULL,
    classification text NOT NULL CHECK (classification IN ('read_only', 'mutation')),
    mode text NOT NULL CHECK (mode IN ('display', 'analysis', 'follow')),
    initiator text NOT NULL CHECK (initiator IN ('assistant', 'user')),
    status text NOT NULL CHECK (status IN
        ('running', 'awaiting_confirmation', 'finished', 'failed', 'denied', 'interrupted')),
    exit_code integer,
    output text NOT NULL DEFAULT '',
    output_bytes bigint NOT NULL DEFAULT 0,
    output_lines bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz
);
CREATE INDEX assistant_tool_runs_conversation_idx
    ON assistant_tool_runs (conversation_id, created_at);
