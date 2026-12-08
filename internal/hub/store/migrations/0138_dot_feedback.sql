-- The person's marks on Metis's cards (HRN-2053): a dislike with its reason or «important», kept as the labelling of
-- the event, the case and the filter's arm (with its p at the time). A changed or withdrawn mark is not deleted: its
-- row gets revoked_at and the new mark is a new row, so the history stays.
CREATE TABLE dot_feedback (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    message_id  TEXT NOT NULL,
    reason      TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT '',
    run_id      TEXT NOT NULL DEFAULT '',
    event_id    TEXT NOT NULL DEFAULT '',
    case_id     TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL DEFAULT '',
    thread      TEXT NOT NULL DEFAULT '',
    arm         TEXT NOT NULL DEFAULT '',
    p           DOUBLE PRECISION,
    importance  INTEGER NOT NULL DEFAULT 0,
    created_at  BIGINT NOT NULL,
    revoked_at  BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX dot_feedback_user_at ON dot_feedback (user_id, created_at);
CREATE INDEX dot_feedback_message ON dot_feedback (message_id, revoked_at);
CREATE INDEX dot_feedback_thread ON dot_feedback (user_id, thread, reason);
