-- HRN-2271: Eliminate 1-2.7s per-minute seq scans on dot_worker_runs in
-- observeRecovery, coolingWorkerMachines, machineHealth and holdProviderOnTimeout.
CREATE INDEX IF NOT EXISTS idx_dot_worker_runs_accepted_recovery
    ON dot_worker_runs (user_id, status, finished_at)
    WHERE accepted_as <> '';

CREATE INDEX IF NOT EXISTS idx_dot_worker_runs_user_machine_finished
    ON dot_worker_runs (user_id, machine_id, status, finished_at)
    WHERE machine_id <> '';
