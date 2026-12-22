-- compat: previous
-- Who had the machine before its owner, and since when it is the owner's (docs/hub/machine.md, "Whose data is on it"):
-- what lay on it before then is not the owner's to give to their other machines. taken_from is set by a transfer and by
-- a registration of a machine another person had registered; NULL means nobody is known. owner_at NULL means the
-- moment is not known; for a machine that was registered anew it is created_at then. Additive only.

ALTER TABLE machines ADD COLUMN taken_from TEXT;
ALTER TABLE machines ADD COLUMN owner_at BIGINT;

UPDATE machines SET owner_at = (SELECT MAX(e.created_at) FROM auth_events e
        WHERE e.detail = machines.id AND e.kind IN ('machine_owner_changed', 'machine_keys_accepted'))
    WHERE connected_by IS NOT NULL;

-- Machines registered anew before the hub took note of it: another person of the same space had a machine of the same
-- name, account and platform that has not been seen since. Nothing leaves a machine by this guess; it only holds back.
UPDATE machines SET taken_from = (SELECT p.created_by FROM machines p
        WHERE p.id <> machines.id AND p.created_by <> machines.created_by AND p.created_at < machines.created_at
            AND p.hostname = machines.hostname AND p.unix_user = machines.unix_user AND p.os = machines.os AND p.arch = machines.arch
            AND p.last_seen_at <= machines.created_at + 300000
            AND (p.space_id = machines.space_id OR p.space_id IN (SELECT s.space_id FROM memberships s WHERE s.user_id = machines.created_by))
        ORDER BY p.created_at DESC, p.id LIMIT 1)
    WHERE created_by IS NOT NULL AND revoked_at IS NULL;
