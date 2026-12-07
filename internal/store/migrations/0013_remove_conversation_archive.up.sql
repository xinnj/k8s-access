UPDATE assistant_conversations SET status = 'active' WHERE status = 'archived';

ALTER TABLE assistant_conversations DROP COLUMN status;
