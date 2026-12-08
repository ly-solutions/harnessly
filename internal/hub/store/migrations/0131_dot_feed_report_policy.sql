-- Keep the publication contract through machine restarts and older report relays.
ALTER TABLE dot_worker_runs ADD COLUMN report_policy TEXT;
