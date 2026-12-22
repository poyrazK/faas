-- filename: 20261222220139050_agent_mission_channel.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 4: a mission's channel. Topics are created by
-- their first post or subscription. Posts are immutable and numbered per
-- mission under the mission row lock (agent_missions.posts). A
-- subscription keeps one pending wake-up per thread and topic: a new post
-- raises due_seq, and the delivery worker sends only the latest sequence.
-- Everything is deleted with the mission, 30 days after it closes.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_missions
    ADD COLUMN IF NOT EXISTS posts integer NOT NULL DEFAULT 0 CHECK (posts BETWEEN 0 AND 10000),
    ADD COLUMN IF NOT EXISTS topics integer NOT NULL DEFAULT 0 CHECK (topics BETWEEN 0 AND 32);

CREATE TABLE IF NOT EXISTS agent_mission_topics (
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9-]{1,48}$'),
    audience text NOT NULL CHECK (audience IN ('organization','members')),
    last_seq bigint NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, name)
);

CREATE TABLE IF NOT EXISTS agent_mission_posts (
    mission_id uuid NOT NULL,
    seq bigint NOT NULL CHECK (seq BETWEEN 1 AND 10000),
    topic text NOT NULL,
    app text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    call_id text NOT NULL CHECK (char_length(call_id) BETWEEN 1 AND 512),
    body jsonb NOT NULL CHECK (octet_length(body::text) <= 8192),
    artifacts text[] NOT NULL DEFAULT '{}' CHECK (cardinality(artifacts) <= 4),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, seq),
    FOREIGN KEY (mission_id, topic) REFERENCES agent_mission_topics(mission_id, name) ON DELETE CASCADE,
    UNIQUE (endpoint_id, thread_id, call_id)
);
CREATE INDEX IF NOT EXISTS agent_mission_posts_topic_idx ON agent_mission_posts (mission_id, topic, seq);

CREATE TABLE IF NOT EXISTS agent_mission_subscriptions (
    mission_id uuid NOT NULL,
    topic text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    account_id uuid NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    issued_at timestamptz NOT NULL,
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    notified_seq bigint NOT NULL DEFAULT 0,
    due_seq bigint NOT NULL DEFAULT 0,
    next_attempt_at timestamptz,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, topic, endpoint_id, thread_id),
    FOREIGN KEY (mission_id, topic) REFERENCES agent_mission_topics(mission_id, name) ON DELETE CASCADE,
    CHECK (notified_seq <= due_seq)
);
CREATE INDEX IF NOT EXISTS agent_mission_subscriptions_due_idx ON agent_mission_subscriptions (next_attempt_at)
    WHERE next_attempt_at IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_mission_subscriptions;
DROP TABLE IF EXISTS agent_mission_posts;
DROP TABLE IF EXISTS agent_mission_topics;
ALTER TABLE agent_missions DROP COLUMN IF EXISTS posts, DROP COLUMN IF EXISTS topics;
-- +goose StatementEnd
