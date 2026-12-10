-- compat: previous
-- Metis v13 additive schema (HRN-2090, HRN-2091, HRN-2092, HRN-2087):
-- All ALTER TABLE ADD COLUMN statements are nullable for zero-downtime rolling upgrades.
-- 1) Episode identity & deadline classification on dot_case_marks; lifecycle on dot_case_state.
-- 2) Self-cleaning feed card actions & Last-Mile prepared_action on dot_messages.
-- 3) Normalized provider token telemetry (cache read/write, reasoning, tool calls, turns) on dot_costs.
-- 4) Canonical versioned user_world_profile (Personality v2) in dot_user_profiles.
-- 5) Multi-reaction tags (3-layer: tags, learning signals, commands) in dot_card_tags.

ALTER TABLE dot_case_marks ADD COLUMN series_id TEXT;
ALTER TABLE dot_case_marks ADD COLUMN episode_id TEXT;
ALTER TABLE dot_case_marks ADD COLUMN revision INTEGER;
ALTER TABLE dot_case_marks ADD COLUMN needs_review INTEGER;
ALTER TABLE dot_case_marks ADD COLUMN stakes TEXT;
ALTER TABLE dot_case_marks ADD COLUMN effort TEXT;

ALTER TABLE dot_case_state ADD COLUMN lifecycle TEXT;

ALTER TABLE dot_messages ADD COLUMN card_hidden INTEGER;
ALTER TABLE dot_messages ADD COLUMN card_action TEXT;
ALTER TABLE dot_messages ADD COLUMN prepared_action_json TEXT;

ALTER TABLE dot_costs ADD COLUMN tokens_cache_read BIGINT;
ALTER TABLE dot_costs ADD COLUMN tokens_cache_write BIGINT;
ALTER TABLE dot_costs ADD COLUMN tokens_reasoning BIGINT;
ALTER TABLE dot_costs ADD COLUMN tool_calls INTEGER;
ALTER TABLE dot_costs ADD COLUMN llm_turns INTEGER;

CREATE TABLE dot_user_profiles (
    user_id         TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    schema_version  INTEGER NOT NULL DEFAULT 2,
    profile_version BIGINT NOT NULL DEFAULT 1,
    consent_version TEXT NOT NULL DEFAULT '',
    consent_scope   TEXT NOT NULL DEFAULT '',
    profile_json    TEXT NOT NULL DEFAULT '{}',
    updated_at      BIGINT NOT NULL
);

CREATE TABLE dot_card_tags (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    message_id      TEXT NOT NULL,
    case_id         TEXT NOT NULL DEFAULT '',
    tag_id          TEXT NOT NULL,
    layer           TEXT NOT NULL DEFAULT 'tag',
    emoji           TEXT NOT NULL DEFAULT '',
    label           TEXT NOT NULL DEFAULT '',
    reason          TEXT NOT NULL DEFAULT '',
    card_version    BIGINT NOT NULL DEFAULT 0,
    idempotency_key TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    revoked_at      BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX dot_card_tags_user_msg ON dot_card_tags (user_id, message_id, revoked_at);
CREATE INDEX dot_card_tags_user_tag ON dot_card_tags (user_id, tag_id, revoked_at);
CREATE INDEX dot_card_tags_idemp ON dot_card_tags (user_id, idempotency_key);
