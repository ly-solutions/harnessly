CREATE TABLE IF NOT EXISTS dot_worker_timeouts (
  attempt_id TEXT PRIMARY KEY NOT NULL,
  user_id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  finished_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_dot_worker_timeouts_user ON dot_worker_timeouts(user_id, finished_at);
