-- Admin-only LLM debug capture. Capture stays on until an admin stops it.
CREATE TABLE assistant_debug_settings (
    id smallint PRIMARY KEY CHECK (id = 1),
    enabled_at timestamptz,
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO assistant_debug_settings (id) VALUES (1);

CREATE TABLE assistant_llm_debug_runs (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('chat', 'analyze')),
    provider text NOT NULL,
    model text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX assistant_llm_debug_runs_conversation_idx
    ON assistant_llm_debug_runs (conversation_id);
CREATE INDEX assistant_llm_debug_runs_created_idx
    ON assistant_llm_debug_runs (created_at DESC, id DESC);

CREATE TABLE assistant_llm_debug_calls (
    id uuid PRIMARY KEY,
    run_id uuid NOT NULL REFERENCES assistant_llm_debug_runs (id) ON DELETE CASCADE,
    step integer NOT NULL CHECK (step > 0),
    request json NOT NULL,
    response json,
    error text NOT NULL DEFAULT '',
    result text NOT NULL DEFAULT '' CHECK (result IN ('', 'tool_call', 'answer')),
    duration_ms integer NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, step)
);
