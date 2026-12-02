-- compat: previous
-- The rate of POST /events per token, shared by every replica (HRN-1818, docs/hub/event-bus.md, «Свой триггер по
-- API»): a token bucket, one row per token. level is in thousandths of an event, at is when it was last filled (ms).
-- rate and burst are the token's own limit (events a second, events at once); 0 is the installation's default
-- (HUB_EVENTS_EMIT_RATE). owner_id is whose token: a person today, an organization or a team later (HRN-1819).
-- Additive only.

CREATE TABLE bus_emit_limits (
    token_id    TEXT PRIMARY KEY,
    owner_id    TEXT NOT NULL,
    rate        BIGINT NOT NULL,
    burst       BIGINT NOT NULL,
    level       BIGINT NOT NULL,
    at          BIGINT NOT NULL
);
