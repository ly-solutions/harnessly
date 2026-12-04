-- compat: previous

ALTER TABLE dot_messages ADD COLUMN thread_id TEXT;
CREATE INDEX IF NOT EXISTS idx_dot_messages_thread ON dot_messages (user_id, thread_id, created_at, id);
