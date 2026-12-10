-- compat: previous
-- Metis vNext context graph: one registry of the places where a person's information lives (a chat, a channel, a
-- group, a mail thread or label, a calendar, a document, a folder, a URL, a tracker project, a dashboard) and one table
-- of the links between the person's cases, spheres, places, people and keys. Not to be confused with `sources` (0101):
-- that is the event feed of a connection, this is the place itself.
--
-- dot_sources keeps what a place gave so far: alpha/beta are the Beta prior of «a read here helped», tail_risk is kept
-- apart from it so that a rare place with critical news (a dean's office writing once a term) never sinks with misses.
-- origin is 'user' when the person named the place, 'learned' when the hub found it by reads and links.
-- sensitive keeps the place out of every projection that leaves the hub (the cheap filter's prompt).
--
-- dot_edges is bi-temporal: valid_from/valid_to is when the link holds in the world, known_from/known_to when the hub
-- knew it; closed_at closes a link at once, whatever its weight (nothing is deleted). hits/misses count the reads that
-- confirmed or did not confirm it, for decay and stability. rel is one of: about_source, involves_person,
-- part_of_sphere, blocks_or_depends, conflicts_with, supersedes, same_as, key_of_case.
--
-- dot_run_evidence gains the place and the case a read was about, whether it found something (hit), whether the run
-- cited it (cited) and whether what it gave survived a week without being replaced (survived_7d): the learning signal.
-- Additive only: the previous release never reads these tables or columns. Times are Unix milliseconds.

CREATE TABLE dot_sources (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind            TEXT NOT NULL,
    locator         TEXT NOT NULL,
    title           TEXT NOT NULL DEFAULT '',
    what_lives_here TEXT NOT NULL DEFAULT '',
    alpha           REAL NOT NULL DEFAULT 1,
    beta            REAL NOT NULL DEFAULT 1,
    tail_risk       REAL NOT NULL DEFAULT 0,
    hits            INTEGER NOT NULL DEFAULT 0,
    last_hit_at     BIGINT NOT NULL DEFAULT 0,
    origin          TEXT NOT NULL DEFAULT 'learned',
    sensitive       INTEGER NOT NULL DEFAULT 0,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
CREATE UNIQUE INDEX dot_sources_locator ON dot_sources (user_id, kind, locator);
CREATE INDEX dot_sources_user ON dot_sources (user_id, updated_at);

CREATE TABLE dot_edges (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    from_kind    TEXT NOT NULL,
    from_id      TEXT NOT NULL,
    rel          TEXT NOT NULL,
    to_kind      TEXT NOT NULL,
    to_id        TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT '',
    evidence_ref TEXT NOT NULL DEFAULT '',
    weight       REAL NOT NULL DEFAULT 1,
    hits         INTEGER NOT NULL DEFAULT 1,
    misses       INTEGER NOT NULL DEFAULT 0,
    valid_from   BIGINT NOT NULL DEFAULT 0,
    valid_to     BIGINT NOT NULL DEFAULT 0,
    known_from   BIGINT NOT NULL DEFAULT 0,
    known_to     BIGINT NOT NULL DEFAULT 0,
    closed_at    BIGINT NOT NULL DEFAULT 0,
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL
);
CREATE INDEX dot_edges_from ON dot_edges (user_id, from_kind, from_id, closed_at);
CREATE INDEX dot_edges_to ON dot_edges (user_id, to_kind, to_id, closed_at);
-- One open link per (from, rel, to): a repeat strengthens it instead of making a second row.
CREATE UNIQUE INDEX dot_edges_open ON dot_edges (user_id, from_kind, from_id, rel, to_kind, to_id) WHERE closed_at = 0;

ALTER TABLE dot_run_evidence ADD COLUMN source_id TEXT;
ALTER TABLE dot_run_evidence ADD COLUMN case_id TEXT;
ALTER TABLE dot_run_evidence ADD COLUMN hit INTEGER;
ALTER TABLE dot_run_evidence ADD COLUMN cited INTEGER;
ALTER TABLE dot_run_evidence ADD COLUMN survived_7d INTEGER;
CREATE INDEX IF NOT EXISTS idx_dot_run_evidence_source ON dot_run_evidence (user_id, source_id);
