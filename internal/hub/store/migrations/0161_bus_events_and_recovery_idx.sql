-- HRN-2271: Eliminate 1-2s disk seq scans in observeRecovery (275MB/min) and
-- eventbus.(*Bus).List / userRepliedAfterEvent on 600k-row bus_events.
CREATE INDEX IF NOT EXISTS bus_events_owner_thread_seq
    ON bus_events (owner_id, thread, seq)
    WHERE thread <> '';

CREATE INDEX IF NOT EXISTS idx_dot_worker_runs_pending_recovery
    ON dot_worker_runs (user_id)
    WHERE accepted_as <> '' AND status NOT IN ('done', 'skipped');
