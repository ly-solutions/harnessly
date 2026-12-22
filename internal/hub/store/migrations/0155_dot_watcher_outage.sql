-- compat: previous
-- A watcher whose machine does not answer is not a broken script: when the outage began and how many times it was tried
-- since. The hub tries again with growing pauses (throttled_until); null or 0 means no outage.
ALTER TABLE dot_watchers ADD COLUMN outage_at BIGINT;
ALTER TABLE dot_watchers ADD COLUMN outage_tries INTEGER;
