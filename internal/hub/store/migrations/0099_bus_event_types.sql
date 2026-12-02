-- compat: previous
-- Own triggers by API (HRN-1818, docs/hub/event-bus.md, «Свой триггер по API»): a kind of event a person's own system
-- sends with POST /events, declared ahead with an optional JSON schema of its facts. A declared kind checks the facts
-- of every event of it; an undeclared one is taken as it comes. owner_id is the person today; an organization or a
-- team (HRN-1819) becomes another kind of owner of the same row, so the key names no person. Additive only.

CREATE TABLE bus_event_types (
    owner_id    TEXT NOT NULL,
    source      TEXT NOT NULL,
    type        TEXT NOT NULL,
    schema      TEXT NOT NULL,
    created_by  TEXT NOT NULL,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL,
    PRIMARY KEY (owner_id, source, type)
);
