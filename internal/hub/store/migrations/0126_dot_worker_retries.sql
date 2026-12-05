-- compat: previous

ALTER TABLE dot_worker_runs ADD COLUMN retry_count INTEGER;
