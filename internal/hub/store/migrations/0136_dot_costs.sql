-- What Metis spends, by stage (HRN-2049): one row per priced call or run — the cheap filter, reading attachments, the
-- sorting, the work step, a watcher's check, a case's continuation, upkeep. A run's row is first the machine's own count
-- (Claude Code's statusline at API prices) and is then replaced by the sum of usage_calls of its agent session once
-- they arrive (source 'usage'). Day sums are read with GROUP BY over (user_id, at). Additive: an older hub never reads it.
CREATE TABLE dot_costs (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    run_id      TEXT NOT NULL DEFAULT '',
    stage       TEXT NOT NULL,
    arm         TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL DEFAULT '',
    via         TEXT NOT NULL DEFAULT '',
    session_key TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL DEFAULT '',
    tokens_in   BIGINT NOT NULL DEFAULT 0,
    tokens_out  BIGINT NOT NULL DEFAULT 0,
    cost_micros BIGINT NOT NULL DEFAULT 0,
    at          BIGINT NOT NULL
);
CREATE INDEX dot_costs_user_at ON dot_costs (user_id, at);
CREATE INDEX dot_costs_session ON dot_costs (session_key);

