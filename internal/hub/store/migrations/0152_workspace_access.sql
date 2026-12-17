-- compat: previous
-- HRN-2187. One pending request per machine. It confers no right to open
-- the machine. A reminder replaces the timestamp, even across replicas.
CREATE TABLE machine_workspace_requests (
    machine_id   TEXT NOT NULL PRIMARY KEY REFERENCES machines(id) ON DELETE CASCADE,
    space_id     TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    state        TEXT NOT NULL,
    first_at     BIGINT NOT NULL,
    requested_at BIGINT NOT NULL
);
CREATE INDEX machine_workspace_requests_space ON machine_workspace_requests(space_id);

-- Only opaque keys are kept. Contents and recipients are computed from
-- current rights and current facts, independent of the personal inbox.
CREATE TABLE admin_notification_reads (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_key  TEXT NOT NULL,
    notice_id  TEXT NOT NULL,
    PRIMARY KEY (user_id, event_key)
);
