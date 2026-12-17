-- compat: previous
-- Consent is a web-session decision, never part of the agent-editable rule.
CREATE TABLE automation_reply_consents (
    rule_id TEXT NOT NULL PRIMARY KEY REFERENCES automation_rules(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    granted_at BIGINT NOT NULL
);

-- No message contents or credentials here. Keep the effect key across deletion
-- and re-creation of rules so that replay cannot send the same answer twice.
CREATE TABLE automation_reply_outbox (
    effect_key TEXT NOT NULL PRIMARY KEY,
    run_id TEXT NOT NULL,
    rule_id TEXT NOT NULL,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    granted_at BIGINT NOT NULL,
    created_at BIGINT NOT NULL,
    changed_at BIGINT NOT NULL,
    status TEXT NOT NULL,
    receipt TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX automation_reply_by_run ON automation_reply_outbox(run_id);
CREATE INDEX automation_reply_due ON automation_reply_outbox(status,changed_at);
