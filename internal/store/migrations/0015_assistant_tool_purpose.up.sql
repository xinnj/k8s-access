-- The model's one-sentence description of a command, shown as the card title instead of
-- repeating the command arguments. Typed commands have no purpose.
ALTER TABLE assistant_tool_runs ADD COLUMN purpose text NOT NULL DEFAULT '';
