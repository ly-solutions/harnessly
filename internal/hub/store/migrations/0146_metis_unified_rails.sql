-- Metis Unified Rails v3 (HRN-2099: HRN-2100, HRN-2101, HRN-2102):
-- - Hierarchical model fallback chains (System -> Org -> Person -> Routine) with allow/deny and payer isolation
-- - Shared DB circuit-breaker keyed by (payer_key, provider) with half-open probe state
-- - Hub-side Evidence Registry for strict zero-hallucination digests
-- - Unified schedule/memory/style/schema columns on dot_watchers
-- - Idempotent (watcher_id, slot_utc) + actual model/fallback/error telemetry on dot_worker_runs & automation_runs

CREATE TABLE IF NOT EXISTS dot_model_chains (
    scope_kind  TEXT NOT NULL, -- system | org | person
    scope_id    TEXT NOT NULL, -- '' for system, org_id or user_id otherwise
    policy_json TEXT NOT NULL,
    updated_by  TEXT NOT NULL DEFAULT '',
    updated_at  BIGINT NOT NULL,
    PRIMARY KEY (scope_kind, scope_id)
);

CREATE TABLE IF NOT EXISTS dot_provider_breakers (
    payer_key       TEXT NOT NULL,
    provider        TEXT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'closed', -- closed | open | half_open
    reason          TEXT NOT NULL DEFAULT '',
    failures        INTEGER NOT NULL DEFAULT 0,
    opened_at       BIGINT NOT NULL DEFAULT 0,
    cooldown_until  BIGINT NOT NULL DEFAULT 0,
    probe_in_flight INTEGER NOT NULL DEFAULT 0,
    updated_at      BIGINT NOT NULL,
    PRIMARY KEY (payer_key, provider)
);

CREATE TABLE IF NOT EXISTS dot_run_evidence (
    id           TEXT PRIMARY KEY,
    run_id       TEXT NOT NULL,
    user_id      TEXT NOT NULL,
    source_kind  TEXT NOT NULL DEFAULT '',
    source_url   TEXT NOT NULL DEFAULT '',
    tool_name    TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'ok', -- ok | error | timeout | signin
    summary      TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL DEFAULT '',
    observed_at  BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_dot_run_evidence_run ON dot_run_evidence(run_id, observed_at);
CREATE INDEX IF NOT EXISTS idx_dot_run_evidence_user ON dot_run_evidence(user_id, observed_at);

ALTER TABLE dot_watchers ADD COLUMN schedule_json TEXT;
ALTER TABLE dot_watchers ADD COLUMN memory_text TEXT;
ALTER TABLE dot_watchers ADD COLUMN style_skill TEXT;
ALTER TABLE dot_watchers ADD COLUMN output_schema_json TEXT;
ALTER TABLE dot_watchers ADD COLUMN model_chain_json TEXT;
ALTER TABLE dot_watchers ADD COLUMN notify_when TEXT;
ALTER TABLE dot_watchers ADD COLUMN next_fire_at BIGINT;

CREATE INDEX IF NOT EXISTS idx_dot_watchers_next_fire ON dot_watchers(next_fire_at);

ALTER TABLE dot_worker_runs ADD COLUMN slot_key TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN actual_provider TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN actual_model TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN fallback_trail_json TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN error_code TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN error_hint TEXT;
ALTER TABLE dot_worker_runs ADD COLUMN envelope_json TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_dot_worker_runs_slot ON dot_worker_runs(slot_key) WHERE slot_key IS NOT NULL AND slot_key <> '';

ALTER TABLE automation_runs ADD COLUMN actual_provider TEXT;
ALTER TABLE automation_runs ADD COLUMN actual_model TEXT;
ALTER TABLE automation_runs ADD COLUMN fallback_trail_json TEXT;
ALTER TABLE automation_runs ADD COLUMN error_code TEXT;
ALTER TABLE automation_runs ADD COLUMN error_hint TEXT;
ALTER TABLE automation_runs ADD COLUMN cost_micros BIGINT;
