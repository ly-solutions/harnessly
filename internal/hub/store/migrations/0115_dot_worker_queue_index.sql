-- compat: previous

-- Worker placement counts active runs of a trigger by machine.
CREATE INDEX dot_worker_runs_trigger_status_machine ON dot_worker_runs (trigger_kind, status, machine_id);
