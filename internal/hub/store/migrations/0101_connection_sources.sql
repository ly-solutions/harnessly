-- compat: previous
-- Connections and triggers live in the hub (HRN-1822, docs/hub/sources.md): the hub keeps the definition of a managed
-- connection, the approved versions of its sources and their state, and binds the connection to one machine with an
-- epoch; the machine only runs it. Only the hub writes these tables. Additive only: a revision without them never
-- reads them. Times are Unix milliseconds.
--
-- The lock order of every transaction over them: connection_bindings → sources → source_state → hook_spool → bus_seq →
-- bus_triggers.

-- A connection: an account, a session, a process. scope is user, team or org, owner_id whose. config never holds a
-- secret. source_class is cursor, ack or exclusive. requires is a JSON list (node, uvx, engine>=N, machine:<id>).
-- origin is the machine it was made on. managed says the hub binds and runs it; 0 is the machine's own, as before.
CREATE TABLE connections (
    id            TEXT PRIMARY KEY,
    scope         TEXT NOT NULL DEFAULT 'user',
    owner_id      TEXT NOT NULL,
    org_id        TEXT NOT NULL DEFAULT '',
    space_id      TEXT NOT NULL DEFAULT '',
    kind          TEXT NOT NULL,
    name          TEXT NOT NULL DEFAULT '',
    config        TEXT NOT NULL DEFAULT '{}',
    auth          TEXT NOT NULL DEFAULT '{"kind":"none"}',
    source_class  TEXT NOT NULL DEFAULT 'cursor',
    requires      TEXT NOT NULL DEFAULT '[]',
    origin        TEXT NOT NULL DEFAULT '',
    version       BIGINT NOT NULL DEFAULT 1,
    managed       INTEGER NOT NULL DEFAULT 0,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);
CREATE INDEX connections_owner ON connections (owner_id);

-- The machine that runs a connection now, and the epoch of that binding: every new binding counts it on, and a commit of
-- an older epoch is refused. machine_id '' is a connection bound nowhere. acked_at is when the machine acknowledged
-- the binding (0: not yet). prev_machine and rebound_at keep a binding from going back and forth. waiting says why a
-- connection has no machine to go to.
CREATE TABLE connection_bindings (
    connection_id  TEXT PRIMARY KEY,
    machine_id     TEXT NOT NULL DEFAULT '',
    epoch          BIGINT NOT NULL DEFAULT 0,
    bound_at       BIGINT NOT NULL DEFAULT 0,
    acked_at       BIGINT NOT NULL DEFAULT 0,
    prev_machine   TEXT NOT NULL DEFAULT '',
    rebound_at     BIGINT NOT NULL DEFAULT 0,
    reason         TEXT NOT NULL DEFAULT '',
    waiting        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX connection_bindings_machine ON connection_bindings (machine_id);

-- A source of events of a connection. approved_version is the hash of its version a person approved ('' : none, the
-- source does not run). start_mode is the mode its trigger gets on its first event; the mode itself lives in
-- bus_triggers.
CREATE TABLE sources (
    id                TEXT PRIMARY KEY,
    connection_id     TEXT NOT NULL,
    owner_id          TEXT NOT NULL,
    enabled           INTEGER NOT NULL DEFAULT 1,
    approved_version  TEXT NOT NULL DEFAULT '',
    start_mode        TEXT NOT NULL DEFAULT '',
    created_at        BIGINT NOT NULL,
    updated_at        BIGINT NOT NULL
);
CREATE INDEX sources_connection ON sources (connection_id);

-- The versions of a source: its spec (a recipe, a connector's config), and the read tools a person confirmed.
CREATE TABLE source_versions (
    source_id    TEXT NOT NULL,
    hash         TEXT NOT NULL,
    spec         TEXT NOT NULL,
    read_tools   TEXT NOT NULL DEFAULT '[]',
    approved_by  TEXT NOT NULL DEFAULT '',
    approved_at  BIGINT NOT NULL DEFAULT 0,
    created_at   BIGINT NOT NULL,
    PRIMARY KEY (source_id, hash)
);

-- The state of a source: seq counts the commits applied, last_commit_id is the last one, cursor the source's semantic
-- cursor, memo the connector's small record (sealed). skips counts the events dropped as invalid.
CREATE TABLE source_state (
    source_id       TEXT PRIMARY KEY,
    seq             BIGINT NOT NULL DEFAULT 0,
    last_commit_id  TEXT NOT NULL DEFAULT '',
    cursor          TEXT NOT NULL DEFAULT '',
    memo            TEXT NOT NULL DEFAULT '',
    skips           BIGINT NOT NULL DEFAULT 0,
    last_ok         BIGINT NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    updated_at      BIGINT NOT NULL DEFAULT 0
);

-- The last beat of a machine that runs managed sources: one row per machine, beat is JSON. A row is made when a
-- machine that speaks sources.v1 says hello.
CREATE TABLE executor_beats (
    machine_id  TEXT PRIMARY KEY,
    beat        TEXT NOT NULL DEFAULT '{}',
    at          BIGINT NOT NULL DEFAULT 0
);
