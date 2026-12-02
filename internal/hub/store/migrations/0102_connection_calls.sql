-- compat: previous
-- Stage 2 of connections in the hub (HRN-1822, docs/hub/sources.md): the tools of a managed connection as its holder
-- published them, so an agent on any machine of the owner finds them; and the journal of the calls agents made through
-- the holder — who, which connection and tool, sizes, outcome, time; never the arguments nor the answer. Only the hub
-- writes these tables. Additive only. Times are Unix milliseconds.

-- The catalog of a connection: tools is the JSON list (name, description, inputSchema, annotations), epoch the binding
-- whose holder sent it, hash its digest.
CREATE TABLE connection_tools (
    connection_id  TEXT PRIMARY KEY,
    epoch          BIGINT NOT NULL DEFAULT 0,
    hash           TEXT NOT NULL DEFAULT '',
    tools          TEXT NOT NULL DEFAULT '[]',
    updated_at     BIGINT NOT NULL DEFAULT 0
);

-- One call of a tool through the holder. outcome is ok, failed, not_holder, too_large, offline, unknown, denied,
-- no_executor or unreadable.
CREATE TABLE connection_calls (
    id              TEXT PRIMARY KEY,
    call_id         TEXT NOT NULL,
    connection_id   TEXT NOT NULL,
    caller_user     TEXT NOT NULL DEFAULT '',
    caller_machine  TEXT NOT NULL DEFAULT '',
    holder          TEXT NOT NULL DEFAULT '',
    tool            TEXT NOT NULL,
    args_bytes      BIGINT NOT NULL DEFAULT 0,
    result_bytes    BIGINT NOT NULL DEFAULT 0,
    outcome         TEXT NOT NULL,
    took_ms         BIGINT NOT NULL DEFAULT 0,
    at              BIGINT NOT NULL
);
CREATE INDEX connection_calls_connection ON connection_calls (connection_id, at);
