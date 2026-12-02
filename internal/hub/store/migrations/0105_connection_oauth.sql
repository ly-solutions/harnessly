-- compat: previous
-- OAuth of managed connections lives in the hub (HRN-1822, stage 2, docs/hub/sources.md «OAuth в хабе»): the client,
-- the tokens and the refresh lease of a connection whose auth is oauth2_code, and the sign-ins waiting for their
-- callback. Only the hub writes these tables. Additive only. Times are Unix milliseconds. Every secret is sealed with a
-- key of the owner derived from the hub's master key, the connection's id bound in.

-- One row per OAuth connection. route is the route asked for (auto, direct, via_machine), route_now the one in use,
-- direct_checked_at when direct was last tried. lease_epoch counts the refresh leases: a result is taken only with the
-- epoch it was started under, so a replica that got its answer after the lease was taken over writes nothing.
-- intent is the refresh in flight (JSON: epoch, route, machine, started, state, deadline); '' when none. applied_lease
-- is the lease whose answer gave the tokens. status is ok, relogin, no_path, pending or new.
CREATE TABLE connection_oauth (
    connection_id      TEXT PRIMARY KEY,
    authorize_endpoint TEXT NOT NULL DEFAULT '',
    token_endpoint     TEXT NOT NULL DEFAULT '',
    register_endpoint  TEXT NOT NULL DEFAULT '',
    scope              TEXT NOT NULL DEFAULT '',
    resource           TEXT NOT NULL DEFAULT '',
    client_id          TEXT NOT NULL DEFAULT '',
    client_secret      TEXT NOT NULL DEFAULT '',
    auth_method        TEXT NOT NULL DEFAULT 'none',
    access_token       TEXT NOT NULL DEFAULT '',
    access_expires     BIGINT NOT NULL DEFAULT 0,
    refresh_token      TEXT NOT NULL DEFAULT '',
    route              TEXT NOT NULL DEFAULT 'auto',
    route_now          TEXT NOT NULL DEFAULT 'direct',
    direct_checked_at  BIGINT NOT NULL DEFAULT 0,
    lease_epoch        BIGINT NOT NULL DEFAULT 0,
    lease_until        BIGINT NOT NULL DEFAULT 0,
    intent             TEXT NOT NULL DEFAULT '',
    applied_lease      BIGINT NOT NULL DEFAULT 0,
    status             TEXT NOT NULL DEFAULT 'new',
    last_error         TEXT NOT NULL DEFAULT '',
    refreshes          BIGINT NOT NULL DEFAULT 0,
    updated_at         BIGINT NOT NULL DEFAULT 0
);

-- A sign-in waiting for its callback: state is the random value in the redirect, verifier the PKCE verifier (sealed).
-- The row goes with the callback or after its expiry; the code itself is never kept.
CREATE TABLE connection_oauth_flows (
    state          TEXT PRIMARY KEY,
    connection_id  TEXT NOT NULL,
    owner_id       TEXT NOT NULL,
    verifier       TEXT NOT NULL,
    redirect_uri   TEXT NOT NULL,
    created_at     BIGINT NOT NULL
);
CREATE INDEX connection_oauth_flows_created ON connection_oauth_flows (created_at);
