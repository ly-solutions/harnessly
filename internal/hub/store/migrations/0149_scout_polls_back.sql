-- compat: previous
-- HRN-2109: on 2026-12-04 at 19:27 UTC the dedupe of scout polls turned off those of the earliest connection of each
-- service, and on 12-05 the later copies, the only ones still polled, were removed (HRN-1991). What that one pass turned
-- off comes back; the dedupe then settles whatever a person's own connector already covers.

UPDATE sources SET enabled = 1
WHERE enabled = 0 AND updated_at BETWEEN 1796412420000 AND 1796412510000
  AND id IN (SELECT source_id FROM dot_scout_sources);
