ALTER TABLE dot_worker_runs ADD COLUMN accepted_as TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN report_outcome TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN recover_at BIGINT;
CREATE INDEX dot_worker_recovery_due ON dot_worker_runs (status, recover_at);
ALTER TABLE dot_settings ADD COLUMN recovery_count BIGINT;
ALTER TABLE dot_settings ADD COLUMN recovery_last_report BIGINT;
ALTER TABLE dot_settings ADD COLUMN recovery_alert BIGINT;
