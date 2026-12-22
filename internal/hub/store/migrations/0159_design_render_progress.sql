-- compat: previous
-- An export on the render worker as the page follows it (docs/hub/render-worker.md): the slide it is at of how many,
-- whether a person stopped it, what its finished file goes without, worded for the person, and who waits for it
-- (JSON {user: last heard, unix ms}). Additive only: the previous binary reads a stopped export as a failed one.
ALTER TABLE design_render_jobs ADD COLUMN slide INTEGER;
ALTER TABLE design_render_jobs ADD COLUMN slides INTEGER;
ALTER TABLE design_render_jobs ADD COLUMN canceled INTEGER;
ALTER TABLE design_render_jobs ADD COLUMN note TEXT;
ALTER TABLE design_render_jobs ADD COLUMN waiters TEXT;
