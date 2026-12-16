-- VictoriaLogs is a second log-store implementation behind the log-search adapter.
ALTER TABLE log_sources DROP CONSTRAINT IF EXISTS log_sources_kind_check;
ALTER TABLE log_sources ADD CONSTRAINT log_sources_kind_check
    CHECK (kind IN ('elasticsearch', 'victorialogs'));
