ALTER TABLE groups ADD COLUMN ai_access boolean NOT NULL DEFAULT false;
UPDATE groups SET ai_access = true;
