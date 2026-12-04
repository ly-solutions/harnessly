CREATE TABLE dot_case_entities (
    item_id TEXT PRIMARY KEY REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    ref TEXT NOT NULL,
    connection_id TEXT NOT NULL DEFAULT '',
    snapshot TEXT NOT NULL DEFAULT '',
    closed INTEGER NOT NULL DEFAULT 0,
    checked_at BIGINT NOT NULL DEFAULT 0
);
