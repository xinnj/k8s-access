-- VictoriaLogs sources cannot exist under the narrower kind list, so they are removed.
DELETE FROM log_sources WHERE kind = 'victorialogs';
ALTER TABLE log_sources DROP CONSTRAINT IF EXISTS log_sources_kind_check;
ALTER TABLE log_sources ADD CONSTRAINT log_sources_kind_check
    CHECK (kind IN ('elasticsearch'));
