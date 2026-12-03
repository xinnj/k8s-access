DROP TABLE IF EXISTS assistant_tool_runs;
DROP TABLE IF EXISTS assistant_messages;
DROP TABLE IF EXISTS assistant_conversations;
DROP TABLE IF EXISTS llm_settings;
DROP INDEX IF EXISTS kubeconfigs_source_idx;
ALTER TABLE kubeconfigs DROP COLUMN IF EXISTS source;
