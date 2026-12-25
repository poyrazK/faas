-- filename: 20261225071533100_agent_conversations.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- Each statement commits on its own, so no two of the tables that the foreign
-- keys reference stay locked while the next table is awaited.
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- ADR-20261224213000: a conversation is a series of agent runs, one per
-- message. The agent version is fixed when it starts.
CREATE TABLE IF NOT EXISTS agent_conversations (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id               uuid NOT NULL, -- goes with its agent
    agent_id                 uuid NOT NULL,
    agent_version            integer NOT NULL,
    tenant_id                uuid,
    dedupe_key               text CHECK (char_length(dedupe_key) BETWEEN 1 AND 200),
    inputs                   jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(inputs) = 'object'),
    checkout_repository      text CHECK (checkout_repository ~ '^[A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,100}$'),
    checkout_commit          text CHECK (checkout_commit ~ '^[0-9a-f]{40}$'),
    checkout_installation_id bigint CHECK (checkout_installation_id > 0),
    input_untrusted          boolean NOT NULL DEFAULT false,
    next_seq                 bigint NOT NULL DEFAULT 1 CHECK (next_seq >= 1),
    created_at               timestamptz NOT NULL DEFAULT now(),
    last_message_at          timestamptz,
    expires_at               timestamptz NOT NULL,
    deleted_at               timestamptz,
    CONSTRAINT agent_conversations_checkout_check CHECK ((checkout_repository IS NULL) = (checkout_commit IS NULL)),
    CONSTRAINT agent_conversations_agent_fkey FOREIGN KEY (account_id, agent_id)
        REFERENCES agents (account_id, id) ON DELETE CASCADE,
    CONSTRAINT agent_conversations_version_fkey FOREIGN KEY (agent_id, agent_version)
        REFERENCES agent_versions (agent_id, version) ON DELETE CASCADE,
    CONSTRAINT agent_conversations_tenant_fkey FOREIGN KEY (account_id, tenant_id)
        REFERENCES platform_tenants (account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_conversations_account_idx ON agent_conversations (account_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_conversations_agent_idx ON agent_conversations (agent_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_conversations_tenant_idx ON agent_conversations (tenant_id, created_at DESC, id DESC)
    WHERE tenant_id IS NOT NULL AND deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS agent_conversations_dedupe_idx ON agent_conversations (agent_id, tenant_id, dedupe_key)
    NULLS NOT DISTINCT WHERE dedupe_key IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_conversations_expires_idx ON agent_conversations (expires_at);
COMMENT ON TABLE agent_conversations IS
    'ADR-20261224213000: conversations with hosted agents; apid writes them, agentd deletes ended ones with their content.';

-- A user message with no run and no error waits for its turn. Its run gives
-- it, and the reply to it, their state.
CREATE TABLE IF NOT EXISTS agent_conversation_messages (
    conversation_id uuid NOT NULL REFERENCES agent_conversations (id) ON DELETE CASCADE,
    seq             bigint NOT NULL CHECK (seq >= 1),
    role            text NOT NULL CHECK (role IN ('user', 'assistant')),
    content         text NOT NULL CHECK (octet_length(content) <= 65536),
    truncated       boolean NOT NULL DEFAULT false,
    untrusted       boolean NOT NULL DEFAULT false,
    dedupe_key      text CHECK (char_length(dedupe_key) BETWEEN 1 AND 200),
    run_id          uuid REFERENCES agent_runs (id) ON DELETE CASCADE,
    error_code      text CHECK (error_code ~ '^[a-z][a-z0-9_]{0,63}$'),
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (conversation_id, seq),
    CONSTRAINT agent_conversation_messages_reply_check CHECK (role = 'user' OR (run_id IS NOT NULL AND dedupe_key IS NULL AND error_code IS NULL)),
    CONSTRAINT agent_conversation_messages_error_check CHECK (error_code IS NULL OR run_id IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_conversation_messages_run_idx ON agent_conversation_messages (run_id, role) WHERE run_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS agent_conversation_messages_dedupe_idx ON agent_conversation_messages (conversation_id, dedupe_key)
    WHERE dedupe_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_conversation_messages_waiting_idx ON agent_conversation_messages (conversation_id, seq)
    WHERE role = 'user' AND run_id IS NULL AND error_code IS NULL;
COMMENT ON TABLE agent_conversation_messages IS
    'ADR-20261224213000: the messages of a conversation and the replies its runs saved.';

-- A browser's access to one conversation. The token itself is never stored.
CREATE TABLE IF NOT EXISTS agent_conversation_tokens (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id uuid NOT NULL REFERENCES agent_conversations (id) ON DELETE CASCADE,
    token_hash      bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    allowed_origins text[] NOT NULL CHECK (cardinality(allowed_origins) BETWEEN 1 AND 10),
    messages_left   integer NOT NULL CHECK (messages_left >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_conversation_tokens_conversation_idx ON agent_conversation_tokens (conversation_id);
CREATE INDEX IF NOT EXISTS agent_conversation_tokens_expires_idx ON agent_conversation_tokens (expires_at);
COMMENT ON TABLE agent_conversation_tokens IS
    'ADR-20261224213000 §10: short-lived tokens a web page uses to talk in one conversation.';

-- What the model of a running turn has said so far; the reply replaces it.
CREATE TABLE IF NOT EXISTS agent_conversation_drafts (
    run_id     uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    call_id    uuid NOT NULL,
    content    text NOT NULL CHECK (octet_length(content) <= 65536),
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE agent_conversation_drafts IS
    'ADR-20261224213000: live text of conversation turns, written by outboundd from the model stream and deleted with the saved reply.';

-- No foreign key, as for the run: the row names an object to delete.
ALTER TABLE agent_run_workspaces ADD COLUMN IF NOT EXISTS conversation_id uuid;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('agent_run_workspaces_conversation_idx') AND NOT indisvalid) THEN
        DROP INDEX agent_run_workspaces_conversation_idx;
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_run_workspaces_conversation_idx ON agent_run_workspaces (conversation_id)
    WHERE conversation_id IS NOT NULL;
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP TABLE IF EXISTS agent_conversation_tokens;
DROP INDEX CONCURRENTLY IF EXISTS agent_run_workspaces_conversation_idx;
ALTER TABLE agent_run_workspaces DROP COLUMN IF EXISTS conversation_id;
DROP TABLE IF EXISTS agent_conversation_drafts;
DROP TABLE IF EXISTS agent_conversation_messages;
DROP TABLE IF EXISTS agent_conversations;
RESET lock_timeout;
