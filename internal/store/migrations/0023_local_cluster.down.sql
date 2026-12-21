-- Local cluster rows have no meaning once the mode is removed.
DELETE FROM clusters WHERE access_mode = 'local';
ALTER TABLE clusters DROP CONSTRAINT IF EXISTS clusters_access_mode_check;
ALTER TABLE clusters ADD CONSTRAINT clusters_access_mode_check
    CHECK (access_mode IN ('tunnel', 'direct'));
