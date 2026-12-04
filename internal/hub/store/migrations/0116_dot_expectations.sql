-- compat: previous

CREATE TABLE dot_expectations (
    item_id TEXT PRIMARY KEY REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    request TEXT NOT NULL,
    plan TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    last_seq BIGINT NOT NULL DEFAULT 0,
    pending_run TEXT NOT NULL DEFAULT '',
    error_day TEXT NOT NULL DEFAULT '',
    error_count INTEGER NOT NULL DEFAULT 0,
    paused INTEGER NOT NULL DEFAULT 0,
    skipped_count BIGINT NOT NULL DEFAULT 0,
    skipped_seq BIGINT NOT NULL DEFAULT 0,
    review_day TEXT NOT NULL DEFAULT ''
);

CREATE TABLE dot_expectation_versions (
    item_id TEXT NOT NULL REFERENCES dot_expectations (item_id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    script TEXT NOT NULL,
    examples TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (item_id, version)
);

CREATE TABLE dot_expectation_events (
    item_id TEXT NOT NULL REFERENCES dot_expectations (item_id) ON DELETE CASCADE,
    seq BIGINT NOT NULL,
    PRIMARY KEY (item_id, seq)
);
