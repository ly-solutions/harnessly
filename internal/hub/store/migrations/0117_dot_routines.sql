-- compat: previous

ALTER TABLE dot_watch_items ADD COLUMN routine_state TEXT NOT NULL DEFAULT '';
ALTER TABLE automation_runs ADD COLUMN dot_worker_id TEXT NOT NULL DEFAULT '';

CREATE TABLE dot_routines (
    rule_id TEXT PRIMARY KEY REFERENCES automation_rules (id) ON DELETE CASCADE,
    item_id TEXT NOT NULL UNIQUE REFERENCES dot_watch_items (id) ON DELETE CASCADE,
    source TEXT NOT NULL,
    instruction TEXT NOT NULL,
    settings TEXT NOT NULL
);

-- The old rules remain the compatibility view and keep their schedule slot and run history.
INSERT INTO dot_watch_items (id, user_id, kind, title, source_kind, status, created_at, updated_at, routine_state)
SELECT 'dw_routine_' || ar.id, ar.owner_id, 'routine', ar.name, 'own',
       CASE WHEN ar.enabled = 1 THEN 'active' ELSE 'done' END, ar.created_at, ar.updated_at, COALESCE(ar.state, '')
FROM automation_rules ar JOIN users u ON u.id = ar.owner_id
WHERE ar.routine IS NOT NULL AND COALESCE((
    SELECT w.enabled FROM rollout_switches w
    WHERE w.feature = 'hub-dot' AND w.machine_id = '*' AND (w.person_email = LOWER(u.email) OR w.person_email = '*')
    ORDER BY CASE WHEN w.person_email = '*' THEN 1 ELSE 0 END LIMIT 1
), 0) = 1;

INSERT INTO dot_routines (rule_id, item_id, source, instruction, settings)
SELECT ar.id, i.id, ar.trigger, ar.prompt_template, ar.routine
FROM automation_rules ar JOIN dot_watch_items i ON i.id = 'dw_routine_' || ar.id
WHERE i.kind = 'routine';
