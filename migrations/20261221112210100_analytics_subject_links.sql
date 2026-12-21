-- filename: 20261221112210100_analytics_subject_links.sql
-- ADR-20261220100138 §1: an identify links an anonymous identifier to a
-- user. Both are stored as analytics subject hashes (sha256 of environment
-- and identifier; neither identifier is stored). An anonymous hash links to
-- one user; subject queries resolve units through this table when they run,
-- so stored events are never rewritten.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS analytics_subject_links (
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    anonymous_hash bytea NOT NULL,
    subject_hash bytea NOT NULL,
    source text NOT NULL,
    linked_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (environment_id, anonymous_hash),
    CONSTRAINT analytics_subject_links_chk CHECK (
        length(anonymous_hash) = 32 AND length(subject_hash) = 32 AND anonymous_hash <> subject_hash
        AND source IN ('app', 'server', 'browser'))
);
CREATE INDEX IF NOT EXISTS analytics_subject_links_subject_idx ON analytics_subject_links (environment_id, subject_hash);
CREATE INDEX IF NOT EXISTS analytics_subject_links_linked_at_idx ON analytics_subject_links (linked_at);

-- +goose Down
DROP TABLE IF EXISTS analytics_subject_links;
