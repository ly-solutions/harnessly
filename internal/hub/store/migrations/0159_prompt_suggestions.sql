-- compat: previous
-- Prompt suggestion lifecycle, impressions, outcomes, counterfactual user prompts, and skip diagnostics (HRN-2244).
-- Stored per user inside each hub installation (never shared across installations or users).
CREATE TABLE prompt_suggestions (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    machine_id        TEXT NOT NULL DEFAULT '',
    conversation_id   TEXT NOT NULL DEFAULT '',
    turn_id           TEXT NOT NULL DEFAULT '',
    project_id        TEXT NOT NULL DEFAULT '',
    surface           TEXT NOT NULL DEFAULT 'chat_reply',
    source            TEXT NOT NULL DEFAULT '',
    provider          TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    source_ref        TEXT NOT NULL DEFAULT '',
    suggested_text    TEXT NOT NULL DEFAULT '',
    actual_text       TEXT NOT NULL DEFAULT '',
    confidence        DOUBLE PRECISION,
    safety_class      TEXT NOT NULL DEFAULT '',
    skip_reason       TEXT NOT NULL DEFAULT '',
    outcome           TEXT NOT NULL DEFAULT '',
    dwell_ms          BIGINT NOT NULL DEFAULT 0,
    time_to_action_ms BIGINT NOT NULL DEFAULT 0,
    edit_ratio        DOUBLE PRECISION,
    generated_at      BIGINT NOT NULL,
    shown_at          BIGINT NOT NULL DEFAULT 0,
    resolved_at       BIGINT NOT NULL DEFAULT 0,
    created_at        BIGINT NOT NULL,
    updated_at        BIGINT NOT NULL
);

CREATE INDEX idx_prompt_suggestions_user_time ON prompt_suggestions (user_id, created_at DESC);
CREATE INDEX idx_prompt_suggestions_user_conv ON prompt_suggestions (user_id, conversation_id, created_at DESC);
CREATE INDEX idx_prompt_suggestions_user_outcome ON prompt_suggestions (user_id, surface, outcome, created_at DESC);
