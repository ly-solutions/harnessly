-- compat: previous
-- HRN-2140. The original source and the case history stay immutable. This
-- projection can be removed by its own batch. No copied chat text.
CREATE TABLE dot_fact_origins (
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    case_id      TEXT NOT NULL REFERENCES dot_watch_items(id) ON DELETE CASCADE,
    fact_id      TEXT NOT NULL REFERENCES dot_case_facts(id) ON DELETE CASCADE,
    old_ref      TEXT NOT NULL,
    event_ref    TEXT NOT NULL,
    batch_id     TEXT NOT NULL,
    created_at   BIGINT NOT NULL,
    PRIMARY KEY (user_id,fact_id)
);
CREATE INDEX dot_fact_origins_batch ON dot_fact_origins(user_id,batch_id);
