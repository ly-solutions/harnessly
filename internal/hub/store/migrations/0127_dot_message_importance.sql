-- compat: previous

ALTER TABLE dot_messages ADD COLUMN importance INTEGER;
ALTER TABLE dot_messages ADD COLUMN importance_why TEXT;
