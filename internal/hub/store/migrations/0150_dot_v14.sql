-- compat: previous
-- HRN-2140. All state is additive. A review overlays an exact generated
-- line. Neither the old note nor the user's own editing history is rewritten.
CREATE TABLE dot_memory_review (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    case_id TEXT NOT NULL REFERENCES dot_watch_items(id) ON DELETE CASCADE,
    line_hash TEXT NOT NULL,
    batch_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (user_id,case_id,line_hash)
);
CREATE INDEX dot_memory_review_batch ON dot_memory_review(user_id,batch_id);

-- One publication owner per person, scope, object and operation/attempt.
-- No message text, account details, quoted material or raw chat identifiers.
CREATE TABLE dot_episodes (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    episode_id TEXT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 0,
    case_id TEXT NOT NULL DEFAULT '',
    message_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    fingerprint TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT '',
    event_at BIGINT NOT NULL DEFAULT 0,
    lease_until BIGINT NOT NULL DEFAULT 0,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (user_id,episode_id)
);
CREATE INDEX dot_episodes_recent ON dot_episodes(user_id,updated_at);

CREATE TABLE dot_decisions (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    run_id TEXT NOT NULL,
    episode_id TEXT NOT NULL DEFAULT '',
    event_hash TEXT NOT NULL DEFAULT '',
    parent_run TEXT NOT NULL DEFAULT '',
    decision TEXT NOT NULL,
    reason TEXT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 0,
    at BIGINT NOT NULL,
    PRIMARY KEY (user_id,run_id,decision,reason)
);
CREATE INDEX dot_decisions_at ON dot_decisions(user_id,at);
