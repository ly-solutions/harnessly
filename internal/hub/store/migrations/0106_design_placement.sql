-- compat: previous
-- Where a design project lives and which machines hold a copy (HRN-1775, docs/hub/design-access.md):
--   - orgs.design_policy is the organization's rule as JSON: {"placement":"machine|hub","copies":"demand|auto"}. NULL
--     takes the installation's default (instance_defaults 'design_policy').
--   - design_projects.placement is 'machine' (the files stay on the owner's machines, the hub keeps only the row) or
--     'hub'; NULL is 'hub', as every project was before.
--   - design_copies are the machines a person took a project to work on («Взять в работу»): with copies on demand a
--     machine gets the projects its person owns and these.
-- Additive only: the previous binary neither writes nor reads the new column and table.
ALTER TABLE orgs ADD COLUMN design_policy TEXT;
ALTER TABLE design_projects ADD COLUMN placement TEXT;
CREATE TABLE design_copies (
    machine_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    space_id   TEXT NOT NULL,
    taken_by   TEXT NOT NULL,
    taken_at   BIGINT NOT NULL,
    PRIMARY KEY (machine_id, project_id)
);
CREATE INDEX design_copies_space ON design_copies (space_id, project_id);
