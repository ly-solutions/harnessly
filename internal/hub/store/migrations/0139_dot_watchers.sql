-- Watchers on the event bus (HRN-2043): a deterministic expectation of Dot. The spec (internal/watchspec) is kept with
-- its memory, how many times it fired, the chat it was made in (where a broken script goes to be fixed) and its poll.
CREATE TABLE dot_watchers (
    item_id        TEXT PRIMARY KEY REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    spec           TEXT NOT NULL,
    state          TEXT NOT NULL DEFAULT '{}',
    fires          INTEGER NOT NULL DEFAULT 0,
    last_dedupe    TEXT NOT NULL DEFAULT '',
    origin_chat    TEXT NOT NULL DEFAULT '',
    origin_machine TEXT NOT NULL DEFAULT '',
    every_ms       BIGINT NOT NULL DEFAULT 0,
    next_poll_at   BIGINT NOT NULL DEFAULT 0,
    last_event_at  BIGINT NOT NULL DEFAULT 0,
    broken_at      BIGINT NOT NULL DEFAULT 0,
    broken_error   TEXT NOT NULL DEFAULT '',
    handoffs       INTEGER NOT NULL DEFAULT 0,
    -- The keys as exact lists ",a,b,", for the SQL to drop other events before any script; '' when any or a mask.
    listen_types   TEXT NOT NULL DEFAULT '',
    listen_threads TEXT NOT NULL DEFAULT '',
    -- Events dropped at the ceiling of its queue.
    dropped        BIGINT NOT NULL DEFAULT 0,
    -- How deep in a chain of watchers it was made (a watcher's agent → a chat → a new watcher).
    depth          INTEGER NOT NULL DEFAULT 0,
    -- Its budget of the current hour: connection calls, model checks, agent wakeups; past it, it waits.
    budget_at      BIGINT NOT NULL DEFAULT 0,
    calls          INTEGER NOT NULL DEFAULT 0,
    checks         INTEGER NOT NULL DEFAULT 0,
    agents         INTEGER NOT NULL DEFAULT 0,
    throttled_until BIGINT NOT NULL DEFAULT 0,
    -- The chat its last agent action went to, and when: a watcher made there soon after is one level deeper.
    agent_chat     TEXT NOT NULL DEFAULT '',
    agent_at       BIGINT NOT NULL DEFAULT 0,
    -- The pulse: how long a silence is told, and when it was told last.
    pulse_ms       BIGINT NOT NULL DEFAULT 0,
    pulse_told_at  BIGINT NOT NULL DEFAULT 0,
    created_at     BIGINT NOT NULL,
    updated_at     BIGINT NOT NULL
);
CREATE INDEX dot_watchers_poll ON dot_watchers (next_poll_at);

-- The journal of a watcher's effects (a draft, a task, an agent's wakeup, a note): one key per case, action and event,
-- so a repeat (a fixed version, a second watcher of the case, a replay) never does it twice.
CREATE TABLE dot_watcher_effects (
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    item_id    TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    PRIMARY KEY (user_id, key)
);

-- Every evaluation that did something: a firing, an end, an expiry, a broken script. key makes it happen once: the
-- event's seq, the poll's slot, "expired".
CREATE TABLE dot_watcher_firings (
    id         TEXT PRIMARY KEY,
    item_id    TEXT NOT NULL REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    seq        BIGINT NOT NULL DEFAULT 0,
    kind       TEXT NOT NULL,
    outcome    TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    detail     TEXT NOT NULL DEFAULT '{}',
    created_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX dot_watcher_firings_key ON dot_watcher_firings (item_id, key);
CREATE INDEX dot_watcher_firings_item ON dot_watcher_firings (item_id, created_at);

-- The card of a connection: what events it gives, their fields, how to expand an event into its content, push or poll.
CREATE TABLE dot_connection_cards (
    user_id       TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    connection_id TEXT NOT NULL,
    card          TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'draft',
    error         TEXT NOT NULL DEFAULT '',
    checked_at    BIGINT NOT NULL DEFAULT 0,
    updated_at    BIGINT NOT NULL,
    PRIMARY KEY (user_id, connection_id)
);
