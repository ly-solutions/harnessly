-- compat: previous
-- What a person switched off of the items the hub itself puts into the environment: the model providers of the
-- installation document (docs/hub/installation.md). Those items live in the document, not in catalog_items, which
-- env_person_off refers to; so item_id is a plain name here, and a row of a provider the document no longer has does
-- nothing. scope '' is everywhere: the choice is the person's, for all their machines in all their spaces.
CREATE TABLE env_builtin_person_off (
    user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    scope   TEXT NOT NULL DEFAULT '',
    item_id TEXT NOT NULL,
    at      BIGINT NOT NULL,
    PRIMARY KEY (user_id, scope, item_id)
);
