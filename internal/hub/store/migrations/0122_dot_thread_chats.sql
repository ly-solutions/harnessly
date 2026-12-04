-- compat: previous

CREATE TABLE IF NOT EXISTS dot_thread_chats (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    conversation_id TEXT NOT NULL DEFAULT '',
    launch_key TEXT NOT NULL,
    summary_entry_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, thread_id)
);
