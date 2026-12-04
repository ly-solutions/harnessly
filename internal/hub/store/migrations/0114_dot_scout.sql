CREATE UNIQUE INDEX dot_worker_scout_generation ON dot_worker_runs (user_id, dedupe_key) WHERE trigger_kind = 'scout';

CREATE TABLE dot_scout_sources (
    source_id TEXT PRIMARY KEY REFERENCES sources (id) ON DELETE CASCADE,
    connection_id TEXT NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    tool_key TEXT NOT NULL,
    UNIQUE (connection_id, tool_key)
);
