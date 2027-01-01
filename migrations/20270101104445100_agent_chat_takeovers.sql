-- filename: 20270101104445100_agent_chat_takeovers.sql
-- migration-compat: expand
-- ADR-20270101104445: a person of the seller's takes over a customer's chat with an
-- agent, from an inbox page. apid and the capability gateway write all of it.
-- Every step is guarded, so a rerun converges.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Who answers, and who gets an email when a chat waits. Customers read the
-- name.
CREATE TABLE IF NOT EXISTS agent_inbox_people (
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email       text NOT NULL CHECK (octet_length(email) BETWEEN 3 AND 254 AND email = lower(email)),
    name        text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, email)
);

-- One emailed link or one browser of a person. It ends with its person.
CREATE TABLE IF NOT EXISTS agent_inbox_sessions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL,
    email           text NOT NULL,
    link_sha256     text UNIQUE CHECK (link_sha256 ~ '^[0-9a-f]{64}$'),
    session_sha256  text UNIQUE CHECK (session_sha256 ~ '^[0-9a-f]{64}$'),
    expires_at      timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_inbox_sessions_link_or_session CHECK ((link_sha256 IS NULL) <> (session_sha256 IS NULL)),
    CONSTRAINT agent_inbox_sessions_person_fkey FOREIGN KEY (account_id, email) REFERENCES agent_inbox_people(account_id, email) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_inbox_sessions_person_idx ON agent_inbox_sessions (account_id, email);
CREATE INDEX IF NOT EXISTS agent_inbox_sessions_expires_idx ON agent_inbox_sessions (expires_at);

-- joined_email is empty when the seller's own account joined. answer_due_at is
-- when the agent takes the chat back: set by a customer's message the person
-- has not answered.
CREATE TABLE IF NOT EXISTS agent_chat_takeovers (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id       uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    conversation_id  uuid NOT NULL REFERENCES agent_conversations(id) ON DELETE CASCADE,
    state            text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'joined', 'ended')),
    asked_by         text NOT NULL CHECK (asked_by IN ('customer', 'agent', 'seller')),
    reason           text NOT NULL DEFAULT '' CHECK (octet_length(reason) <= 2000),
    asked_at         timestamptz NOT NULL DEFAULT now(),
    joined_at        timestamptz,
    joined_name      text NOT NULL DEFAULT '' CHECK (char_length(joined_name) <= 60),
    joined_email     text NOT NULL DEFAULT '' CHECK (octet_length(joined_email) <= 254),
    answered_at      timestamptz,
    answer_due_at    timestamptz,
    ended_at         timestamptz,
    ended_by         text CHECK (ended_by IN ('person', 'customer', 'timeout')),
    notice_due_at    timestamptz,
    notice_attempts  integer NOT NULL DEFAULT 0 CHECK (notice_attempts >= 0),
    CONSTRAINT agent_chat_takeovers_joined_check CHECK (state <> 'joined' OR joined_at IS NOT NULL),
    CONSTRAINT agent_chat_takeovers_ended_check CHECK ((state = 'ended') = (ended_at IS NOT NULL) AND (ended_at IS NULL) = (ended_by IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_chat_takeovers_open_idx ON agent_chat_takeovers (conversation_id) WHERE state <> 'ended';
CREATE INDEX IF NOT EXISTS agent_chat_takeovers_conversation_idx ON agent_chat_takeovers (conversation_id, asked_at);
CREATE INDEX IF NOT EXISTS agent_chat_takeovers_account_idx ON agent_chat_takeovers (account_id, state, asked_at, id);
CREATE INDEX IF NOT EXISTS agent_chat_takeovers_notice_idx ON agent_chat_takeovers (notice_due_at) WHERE notice_due_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_chat_takeovers_answer_idx ON agent_chat_takeovers (answer_due_at) WHERE state = 'joined';

ALTER TABLE agent_offer_revisions ADD COLUMN IF NOT EXISTS chat_person boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_offer_revisions DROP COLUMN IF EXISTS chat_person;
DROP TABLE IF EXISTS agent_chat_takeovers;
DROP TABLE IF EXISTS agent_inbox_sessions;
DROP TABLE IF EXISTS agent_inbox_people;
