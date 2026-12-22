-- compat: previous
-- The settings of harnessly a person set on one of their machines, for all of their machines (docs/hub/settings-sync.md).
-- One row per setting, so the later of two changes of one setting wins and the other settings are not touched. set_at is
-- when the person set it, in Unix milliseconds; machine_id is where. No secret is kept here. Additive only.

CREATE TABLE person_machine_settings (
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    value      TEXT NOT NULL,
    set_at     BIGINT NOT NULL,
    machine_id TEXT,
    PRIMARY KEY (user_id, name)
);
