-- Why the executor stopped a command: idle, timeout, cancelled, or empty when it exited
-- on its own. Lets a quiet follow read "stopped after 5 minutes without output" instead
-- of a bare exit -1.
ALTER TABLE assistant_tool_runs ADD COLUMN finish_reason text NOT NULL DEFAULT '';
