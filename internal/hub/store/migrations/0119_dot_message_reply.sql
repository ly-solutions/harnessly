-- compat: previous

ALTER TABLE dot_messages ADD COLUMN reply_to TEXT;
ALTER TABLE dot_messages ADD COLUMN pinned INTEGER;
