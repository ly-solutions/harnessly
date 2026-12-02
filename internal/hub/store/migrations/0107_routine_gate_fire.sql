-- compat: previous
-- A routine's precondition and its signal (HRN-1659, docs/hub/routines.md): a gate run on the machine before each run
-- decides whether to wake the agent; a run it lets sleep ends `skipped` (kept a few days, for the schedule's dedupe, and
-- left out of the lists and the daily cap) and only the counts move. A rule can be fired with a text by its owner or,
-- with its fire key, from outside (an alert's webhook); only the key's sha256 is kept.
-- Additive only: the previous binary neither reads nor writes the new columns, and shows a skipped run as it is.
ALTER TABLE automation_rules ADD COLUMN gate_checks INTEGER;
ALTER TABLE automation_rules ADD COLUMN gate_wakes INTEGER;
ALTER TABLE automation_rules ADD COLUMN gate_at BIGINT;
ALTER TABLE automation_rules ADD COLUMN fire_key_hash TEXT;
