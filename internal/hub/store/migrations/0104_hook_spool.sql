-- compat: previous
-- Webhooks the hub keeps (HRN-1822 stage 4, docs/hub/sources.md «Вебхуки»): the hub receives a managed webhook, checks
-- its signature and keeps its body here until the holder of the source's binding consumes it in a commit. Additive
-- only: a revision without these tables never reads them. Times are Unix milliseconds.

-- A body waiting for its holder: sealed per owner (header and body together, the id bound in), deleted in the
-- transaction of the commit that consumes it, or when it expires (72 h). key names the delivery for the events made of
-- it.
CREATE TABLE hook_spool (
    id             TEXT PRIMARY KEY,
    source_id      TEXT NOT NULL,
    connection_id  TEXT NOT NULL,
    owner_id       TEXT NOT NULL,
    delivery_key   TEXT NOT NULL,
    sealed         TEXT NOT NULL,
    size           BIGINT NOT NULL DEFAULT 0,
    received_at    BIGINT NOT NULL,
    expires_at     BIGINT NOT NULL
);
CREATE INDEX hook_spool_source ON hook_spool (source_id, received_at);
CREATE INDEX hook_spool_expires ON hook_spool (expires_at);

-- The deliveries a source took, so the same one sent again makes no second event: the service's delivery id for 72 h,
-- or, from a service that sends none, the digest of the body for a short window (a quick retry), so the same alert sent
-- again later is a new one.
CREATE TABLE hook_seen (
    source_id   TEXT NOT NULL,
    seen_key    TEXT NOT NULL,
    expires_at  BIGINT NOT NULL,
    PRIMARY KEY (source_id, seen_key)
);
CREATE INDEX hook_seen_expires ON hook_seen (expires_at);

-- The machine's old addresses of webhooks the hub took over (/hook/m/<machine>/<connection>): kept for good, so a
-- service that still posts to the old address reaches the hub's source.
CREATE TABLE hook_aliases (
    machine_id  TEXT NOT NULL,
    local_id    TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    created_at  BIGINT NOT NULL,
    PRIMARY KEY (machine_id, local_id)
);
