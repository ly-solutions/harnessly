-- compat: previous
-- HRN-2106: composite index for dot.(*Service).machineHealth query
-- (WHERE user_id = ? AND machine_id <> '' AND finished_at >= ? GROUP BY machine_id)
-- which was logging 202-250ms slow queries on every dispatch tick in PostgreSQL.

CREATE INDEX IF NOT EXISTS idx_dot_worker_runs_user_finished
    ON dot_worker_runs (user_id, finished_at);
