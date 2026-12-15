-- compat: previous
-- 0117 originally copied only accounts in the proactive rollout. Populate the
-- remaining personal catalog without changing a slot, editing a definition,
-- issuing a permission, starting work or resetting a user's pause.
-- A mirror is metadata only. The scheduler still uses automation_rules and
-- dispatch still selects the machine path for legacy gates and chat resumes.
INSERT INTO dot_watch_items (id, user_id, kind, title, source_kind, status, created_at, updated_at, routine_state)
SELECT 'dw_routine_' || ar.id, ar.owner_id, 'routine', ar.name, 'own',
       CASE WHEN ar.enabled = 1 THEN 'active' ELSE 'done' END, ar.created_at, ar.updated_at, COALESCE(ar.state, '')
FROM automation_rules ar JOIN users u ON u.id = ar.owner_id
WHERE ar.routine IS NOT NULL AND substr(trim(ar.routine),1,1) = '{'
  AND substr(ar.id,1,12) <> 'metis_brief_'
  AND NOT EXISTS (SELECT 1 FROM dot_routines dr WHERE dr.rule_id = ar.id)
ON CONFLICT (id) DO NOTHING;

-- An existing watch is safe to associate only with its own owner and kind.
-- Neither half of a pre-existing, complete mapping is overwritten.
INSERT INTO dot_routines (rule_id, item_id, source, instruction, settings)
SELECT ar.id, i.id, ar.trigger, ar.prompt_template, ar.routine
FROM automation_rules ar JOIN dot_watch_items i ON i.id = 'dw_routine_' || ar.id
WHERE i.user_id = ar.owner_id AND i.kind = 'routine'
  AND ar.routine IS NOT NULL AND substr(trim(ar.routine),1,1) = '{'
  AND substr(ar.id,1,12) <> 'metis_brief_'
ON CONFLICT DO NOTHING;
