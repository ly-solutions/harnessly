CREATE TABLE IF NOT EXISTS dot_rules (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  title TEXT NOT NULL,
  instruction TEXT NOT NULL,
  scope TEXT NOT NULL DEFAULT 'all',
  enabled INTEGER NOT NULL DEFAULT 1,
  preset_key TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_dot_rules_user ON dot_rules(user_id, enabled, updated_at);

ALTER TABLE dot_settings ADD COLUMN work_step_floor INTEGER;
