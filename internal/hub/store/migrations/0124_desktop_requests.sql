-- compat: previous
CREATE TABLE desktop_requests (
    id              TEXT PRIMARY KEY NOT NULL,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    machine_id      TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    conversation_id TEXT NOT NULL,
    kind            TEXT NOT NULL,
    started_at      BIGINT NOT NULL,
    expires_at      BIGINT NOT NULL,
    decision        TEXT NOT NULL DEFAULT '',
    call_hash       TEXT NOT NULL DEFAULT '',
    dispatch_device TEXT NOT NULL DEFAULT '',
    UNIQUE (user_id, machine_id, conversation_id, kind)
);
CREATE INDEX desktop_requests_expiry ON desktop_requests (expires_at);
