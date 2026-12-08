-- compat: previous
-- The case of Metis as its own tables (HRN-2045, HRN-2048, the concept of cases HRN-1827): a case stays a row of
-- dot_watch_items kind=case (its id, title, parent, wake_at alarm), and what the concept adds lives beside it, keyed by
-- that id — the state with its version for compare-and-set and merged_into, the members with roles, the keys the router
-- binds events by, the knowledge with source, time and confidence, the history with undo, and the time marks.
-- Additive only: the previous release never reads these tables; existing cases are carried over by the hub (idempotent,
-- nothing removed from dot_watch_items or dot_item_links). Times are Unix milliseconds.

CREATE TABLE dot_case_state (
    case_id         TEXT PRIMARY KEY REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    phase           TEXT NOT NULL DEFAULT 'open',
    waiting_on      TEXT NOT NULL DEFAULT '',
    attention       TEXT NOT NULL DEFAULT 'fyi',
    attention_why   TEXT NOT NULL DEFAULT '',
    attention_until BIGINT NOT NULL DEFAULT 0,
    importance      INTEGER NOT NULL DEFAULT 0,
    version         BIGINT NOT NULL DEFAULT 1,
    merged_into     TEXT NOT NULL DEFAULT '',
    card_message_id TEXT NOT NULL DEFAULT '',
    resolution      TEXT NOT NULL DEFAULT '',
    close_reason    TEXT NOT NULL DEFAULT '',
    last_event_at   BIGINT NOT NULL DEFAULT 0,
    last_machine_id TEXT NOT NULL DEFAULT '',
    last_conversation_id TEXT NOT NULL DEFAULT '',
    reviewed_at     BIGINT NOT NULL DEFAULT 0,
    alarm_at        BIGINT NOT NULL DEFAULT 0,
    rang_at         BIGINT NOT NULL DEFAULT 0,
    rang_importance INTEGER NOT NULL DEFAULT 0,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
CREATE INDEX dot_case_state_user ON dot_case_state (user_id, phase);
CREATE INDEX dot_case_state_attention ON dot_case_state (user_id, attention);
CREATE INDEX dot_case_state_merged ON dot_case_state (merged_into);

CREATE TABLE dot_case_members (
    id         TEXT PRIMARY KEY,
    case_id    TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    person_ref TEXT NOT NULL,
    name       TEXT NOT NULL DEFAULT '',
    role       TEXT NOT NULL DEFAULT 'participant',
    via        TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX dot_case_members_ref ON dot_case_members (case_id, person_ref);
CREATE INDEX dot_case_members_user ON dot_case_members (user_id, person_ref);

CREATE TABLE dot_case_keys (
    id         TEXT PRIMARY KEY,
    case_id    TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,
    value      TEXT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX dot_case_keys_case ON dot_case_keys (case_id, kind, value);
CREATE INDEX dot_case_keys_lookup ON dot_case_keys (user_id, kind, value);

CREATE TABLE dot_case_facts (
    id             TEXT PRIMARY KEY,
    case_id        TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id        TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind           TEXT NOT NULL DEFAULT 'fact',
    subject        TEXT NOT NULL DEFAULT '',
    text           TEXT NOT NULL,
    source_kind    TEXT NOT NULL DEFAULT 'agent',
    source_ref     TEXT NOT NULL DEFAULT '',
    confidence     REAL NOT NULL DEFAULT 0.6,
    created_by     TEXT NOT NULL DEFAULT 'agent',
    established_at BIGINT NOT NULL,
    replaced_by    TEXT NOT NULL DEFAULT '',
    replaced_at    BIGINT NOT NULL DEFAULT 0,
    disputed_with  TEXT NOT NULL DEFAULT '',
    quote          TEXT NOT NULL DEFAULT '',
    created_at     BIGINT NOT NULL
);
CREATE INDEX dot_case_facts_case ON dot_case_facts (case_id, replaced_by);

CREATE TABLE dot_case_log (
    id         TEXT PRIMARY KEY,
    case_id    TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    at         BIGINT NOT NULL,
    actor      TEXT NOT NULL DEFAULT 'hub',
    kind       TEXT NOT NULL,
    summary    TEXT NOT NULL DEFAULT '',
    why        TEXT NOT NULL DEFAULT '',
    ref        TEXT NOT NULL DEFAULT '',
    run_id     TEXT NOT NULL DEFAULT '',
    undo_json  TEXT NOT NULL DEFAULT '',
    undone_at  BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX dot_case_log_case ON dot_case_log (case_id, at);
CREATE INDEX dot_case_log_user ON dot_case_log (user_id, at);

-- An event belongs to several cases (a call touches two of them): each link with its confidence and why, and the run
-- that sorted it, so a wrong link is taken off and that run's changes of the case rolled back; applied_at makes the edit of
-- an event idempotent per (event, case).
CREATE TABLE dot_case_events (
    id         TEXT PRIMARY KEY,
    case_id    TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    event_ref  TEXT NOT NULL,
    run_id     TEXT NOT NULL DEFAULT '',
    confidence REAL NOT NULL DEFAULT 1,
    why        TEXT NOT NULL DEFAULT '',
    removed_at BIGINT NOT NULL DEFAULT 0,
    applied_at BIGINT NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX dot_case_events_ref ON dot_case_events (case_id, event_ref);
CREATE INDEX dot_case_events_run ON dot_case_events (user_id, run_id);

CREATE TABLE dot_case_marks (
    id            TEXT PRIMARY KEY,
    case_id       TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    user_id       TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    label         TEXT NOT NULL DEFAULT '',
    mark_key      TEXT NOT NULL DEFAULT '',
    at            BIGINT NOT NULL DEFAULT 0,
    end_at        BIGINT NOT NULL DEFAULT 0,
    soft_edges    INTEGER NOT NULL DEFAULT 0,
    rrule         TEXT NOT NULL DEFAULT '',
    exdates       TEXT NOT NULL DEFAULT '',
    until_at      BIGINT NOT NULL DEFAULT 0,
    anchor_mark   TEXT NOT NULL DEFAULT '',
    anchor_watch  TEXT NOT NULL DEFAULT '',
    offset_ms     BIGINT NOT NULL DEFAULT 0,
    await_from    TEXT NOT NULL DEFAULT '',
    await_thread  TEXT NOT NULL DEFAULT '',
    await_message TEXT NOT NULL DEFAULT '',
    await_dir     TEXT NOT NULL DEFAULT 'in',
    wait_ms       BIGINT NOT NULL DEFAULT 0,
    duration_ms   BIGINT NOT NULL DEFAULT 0,
    accuracy      TEXT NOT NULL DEFAULT 'minute',
    tz            TEXT NOT NULL DEFAULT '',
    source_kind   TEXT NOT NULL DEFAULT 'agent',
    source_ref    TEXT NOT NULL DEFAULT '',
    confidence    REAL NOT NULL DEFAULT 0.7,
    status        TEXT NOT NULL DEFAULT 'future',
    superseded_by TEXT NOT NULL DEFAULT '',
    watcher_id    TEXT NOT NULL DEFAULT '',
    created_by    TEXT NOT NULL DEFAULT 'agent',
    reached_at    BIGINT NOT NULL DEFAULT 0,
    done_at       BIGINT NOT NULL DEFAULT 0,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);
CREATE INDEX dot_case_marks_case ON dot_case_marks (case_id, status);
CREATE INDEX dot_case_marks_user ON dot_case_marks (user_id, status, at);
