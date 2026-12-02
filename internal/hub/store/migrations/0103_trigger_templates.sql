-- compat: previous
-- Triggers of an organization and a team (HRN-1819, docs/hub/org-triggers.md): an administrator of an organization, a
-- tenant or a team keeps a template of a trigger (a recipe or a webhook and its rule); the hub rolls it out to every
-- member of the scope on the member's own connection of the same service, or runs it once on the organization's
-- connection (a service account). Only the hub writes these tables. Additive only. Times are Unix milliseconds.

-- A template. scope_kind is org, tenant or team, scope_id its id; space_id is the tenant of the scope ('' for an
-- organization). service is the catalog id of the service (or custom-<slug>) a member's connection must be of. kind is
-- recipe or webhook; spec is its JSON, rule the rule (the mode of the trigger). executor is member (each member with
-- their own keys) or service (one connection of the organization, service_connection). deleted_at 0 is a live one.
CREATE TABLE trigger_templates (
    id                  TEXT PRIMARY KEY,
    org_id              TEXT NOT NULL,
    space_id            TEXT NOT NULL DEFAULT '',
    scope_kind          TEXT NOT NULL,
    scope_id            TEXT NOT NULL,
    name                TEXT NOT NULL,
    service             TEXT NOT NULL,
    kind                TEXT NOT NULL DEFAULT 'recipe',
    spec                TEXT NOT NULL DEFAULT '{}',
    rule                TEXT NOT NULL DEFAULT '{}',
    executor            TEXT NOT NULL DEFAULT 'member',
    service_connection  TEXT NOT NULL DEFAULT '',
    route               TEXT NOT NULL DEFAULT '{}',
    version             BIGINT NOT NULL DEFAULT 1,
    created_by          TEXT NOT NULL,
    created_at          BIGINT NOT NULL,
    updated_by          TEXT NOT NULL DEFAULT '',
    updated_at          BIGINT NOT NULL,
    deleted_at          BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX trigger_templates_org ON trigger_templates (org_id);

-- Every version of a template as it was saved: who saved it and when.
CREATE TABLE trigger_template_versions (
    template_id  TEXT NOT NULL,
    version      BIGINT NOT NULL,
    spec         TEXT NOT NULL,
    rule         TEXT NOT NULL,
    executor     TEXT NOT NULL,
    saved_by     TEXT NOT NULL,
    saved_at     BIGINT NOT NULL,
    PRIMARY KEY (template_id, version)
);

-- Where a template is rolled out: one row per member (user_id '' is the organization's own run of a service template).
-- state is active, moving (the member's connection still lives on a machine, not in the hub), needs_connection, off
-- (the member switched it off: opted_out) or error. connection_id and source_id are the member's connection and the
-- source made on it; version the template's version the source runs.
CREATE TABLE trigger_rollouts (
    template_id    TEXT NOT NULL,
    user_id        TEXT NOT NULL,
    state          TEXT NOT NULL,
    connection_id  TEXT NOT NULL DEFAULT '',
    source_id      TEXT NOT NULL DEFAULT '',
    version        BIGINT NOT NULL DEFAULT 0,
    opted_out      INTEGER NOT NULL DEFAULT 0,
    error          TEXT NOT NULL DEFAULT '',
    asked_at       BIGINT NOT NULL DEFAULT 0,
    updated_at     BIGINT NOT NULL,
    PRIMARY KEY (template_id, user_id)
);
CREATE INDEX trigger_rollouts_user ON trigger_rollouts (user_id);
