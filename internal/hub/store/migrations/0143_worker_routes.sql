ALTER TABLE dot_worker_runs ADD COLUMN background_provider TEXT;
CREATE TABLE dot_provider_holds (
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 machine_id TEXT NOT NULL,
 provider TEXT NOT NULL,
 reason TEXT NOT NULL,
 until_at BIGINT NOT NULL,
 PRIMARY KEY(user_id, machine_id, provider)
);
