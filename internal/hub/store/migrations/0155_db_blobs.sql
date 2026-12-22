-- compat: previous
-- Pictures of the chats and dictation audio kept in the hub's bucket instead of a row (docs/hub/db-blobs.md, HRN-2077),
-- only where the operator turned it on (HUB_DB_BLOBS=s3). Each row is one object of the bucket and the one place it
-- belongs to: a chat (scope the machine, item the chat) or a take (scope the person, item the take). orphan_since is
-- when a pass first found that place gone. Additive only, nothing is rewritten here: a new column without a default
-- changes no row, and what the tables hold now is moved in the background or stays where it is.
CREATE TABLE db_blobs (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL,
    scope        TEXT NOT NULL,
    item         TEXT NOT NULL,
    sha256       TEXT NOT NULL,
    size         BIGINT NOT NULL,
    created_at   BIGINT NOT NULL,
    orphan_since BIGINT
);
CREATE INDEX db_blobs_item ON db_blobs (kind, scope, item, sha256);

ALTER TABLE voice_takes ADD COLUMN audio_blob TEXT;
