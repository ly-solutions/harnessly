-- compat: previous

CREATE TABLE IF NOT EXISTS dot_replays (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    started_at BIGINT NOT NULL,
    from_at BIGINT NOT NULL,
    to_at BIGINT NOT NULL,
    version TEXT NOT NULL,
    dataset TEXT NOT NULL,
    status TEXT NOT NULL,
    active_run TEXT NOT NULL DEFAULT '',
    machine_id TEXT NOT NULL DEFAULT '',
    token_hash TEXT NOT NULL DEFAULT '',
    deadline BIGINT NOT NULL DEFAULT 0,
    data_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS dot_replays_owner_recent ON dot_replays (user_id, started_at);
CREATE INDEX IF NOT EXISTS dot_replays_queue ON dot_replays (status, started_at);
CREATE UNIQUE INDEX IF NOT EXISTS dot_replays_owner_active ON dot_replays (user_id) WHERE status IN ('queued', 'running');
CREATE UNIQUE INDEX IF NOT EXISTS dot_replays_single_worker ON dot_replays (status) WHERE status = 'running';
