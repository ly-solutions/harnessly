-- The content of an event of the bus (HRN-2044): the text of a chat message, in a table of its own, sealed with a key of
-- the event's owner (AES-GCM, derived from the hub's master key, bound to the event's id) so that the watchers and the
-- filter of Metis work from the journal. It lives for expires_at (14 days by default, shorter than the journal's row),
-- goes when the person asks, and with the connection that brought it. Never in bus_events, never in a fact. Additive only:
-- a revision without it never reads it.

CREATE TABLE bus_event_content (
    seq        BIGINT PRIMARY KEY,
    owner_id   TEXT NOT NULL,
    event_id   TEXT NOT NULL,
    connection TEXT NOT NULL DEFAULT '',
    enc        TEXT NOT NULL,
    expires_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX bus_event_content_event ON bus_event_content (event_id);
CREATE INDEX bus_event_content_owner ON bus_event_content (owner_id, connection);
CREATE INDEX bus_event_content_expires ON bus_event_content (expires_at);
