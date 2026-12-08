-- compat: previous
-- Hub observations only: no prompt fragments, tokens, tool output or executable instructions.
ALTER TABLE dot_worker_runs ADD COLUMN recovery_checkpoint TEXT;
ALTER TABLE dot_watcher_effects ADD COLUMN delivery_state TEXT;
CREATE INDEX dot_scoped_recovery_history ON dot_worker_runs (user_id, trigger_kind, watch_item_id, finished_at, id) WHERE report_outcome IS NOT NULL;
