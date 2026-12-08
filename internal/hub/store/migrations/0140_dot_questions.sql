-- compat: previous
-- The shared queue of Metis's questions to the person and what Metis knows from the answers (HRN-2047). A worker that
-- did not find an answer in the chats, cases, memory, tracker or CRM puts a question with a default answer here; the hub
-- merges the queue into one message at most three times a day, one question per case, and an answer becomes knowledge
-- with its source and confidence 1. Nothing is deleted: merged, dropped, defaulted and replaced are statuses with a
-- reason. Additive only: the previous release never reads these tables. Times are Unix milliseconds.

CREATE TABLE dot_questions (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    case_id        TEXT NOT NULL DEFAULT '',
    subject        TEXT NOT NULL DEFAULT '',
    subject_key    TEXT NOT NULL DEFAULT '',
    text           TEXT NOT NULL,
    why            TEXT NOT NULL DEFAULT '',
    default_answer TEXT NOT NULL DEFAULT '',
    tried_json     TEXT NOT NULL DEFAULT '[]',
    facts_json     TEXT NOT NULL DEFAULT '[]',
    urgent         INTEGER NOT NULL DEFAULT 0,
    source         TEXT NOT NULL DEFAULT 'worker',
    run_id         TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'queued',
    reason         TEXT NOT NULL DEFAULT '',
    merged_into    TEXT NOT NULL DEFAULT '',
    message_id     TEXT NOT NULL DEFAULT '',
    answer         TEXT NOT NULL DEFAULT '',
    answer_via     TEXT NOT NULL DEFAULT '',
    created_at     BIGINT NOT NULL,
    asked_at       BIGINT NOT NULL DEFAULT 0,
    answered_at    BIGINT NOT NULL DEFAULT 0,
    updated_at     BIGINT NOT NULL
);
CREATE INDEX dot_questions_user ON dot_questions (user_id, status, created_at);
CREATE INDEX dot_questions_message ON dot_questions (user_id, message_id);
CREATE INDEX dot_questions_case ON dot_questions (user_id, case_id, status);

CREATE TABLE dot_knowledge (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    subject     TEXT NOT NULL DEFAULT '',
    subject_key TEXT NOT NULL DEFAULT '',
    text        TEXT NOT NULL,
    source_kind TEXT NOT NULL DEFAULT 'person',
    source_ref  TEXT NOT NULL DEFAULT '',
    confidence  DOUBLE PRECISION NOT NULL DEFAULT 1,
    case_id     TEXT NOT NULL DEFAULT '',
    replaced_by TEXT NOT NULL DEFAULT '',
    replaced_at BIGINT NOT NULL DEFAULT 0,
    created_at  BIGINT NOT NULL
);
CREATE INDEX dot_knowledge_user ON dot_knowledge (user_id, subject_key, replaced_by);
