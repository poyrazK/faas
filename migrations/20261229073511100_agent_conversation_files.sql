-- filename: 20261229073511100_agent_conversation_files.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261224213000 amendment 6: what the model calls of a conversation's
-- turns may cost together, and whether a browser token may send and read files.
ALTER TABLE agent_conversations ADD COLUMN IF NOT EXISTS ai_budget_millicents bigint;
ALTER TABLE agent_conversation_tokens ADD COLUMN IF NOT EXISTS files boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_conversations'::regclass AND conname = 'agent_conversations_ai_budget_check') THEN
        ALTER TABLE agent_conversations ADD CONSTRAINT agent_conversations_ai_budget_check
            CHECK (ai_budget_millicents BETWEEN 1 AND 1000000000000) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- A file a user sends with a message. apid writes the row before the object,
-- and agentd deletes the object before the row. conversation_id and account_id
-- have no foreign key: the row must outlive both until the object is gone.
CREATE TABLE IF NOT EXISTS agent_conversation_files (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL,
    conversation_id uuid NOT NULL,
    message_seq     bigint CHECK (message_seq >= 1), -- null until a message takes it
    name            text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 200),
    bytes           bigint NOT NULL CHECK (bytes >= 1),
    sha256          text CHECK (sha256 ~ '^sha256:[0-9a-f]{64}$'), -- set once the object is stored
    object_key      text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_conversation_files_sent_check CHECK (message_seq IS NULL OR sha256 IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_conversation_files_name_idx ON agent_conversation_files (conversation_id, message_seq, name)
    WHERE message_seq IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_conversation_files_conversation_idx ON agent_conversation_files (conversation_id);
CREATE INDEX IF NOT EXISTS agent_conversation_files_account_idx ON agent_conversation_files (account_id);
CREATE INDEX IF NOT EXISTS agent_conversation_files_unsent_idx ON agent_conversation_files (created_at) WHERE message_seq IS NULL;
COMMENT ON TABLE agent_conversation_files IS
    'ADR-20261224213000 amendment 6: files users sent in conversations; the contents are in the artifact store under object_key.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_conversation_files;
ALTER TABLE agent_conversation_tokens DROP COLUMN IF EXISTS files;
ALTER TABLE agent_conversations DROP COLUMN IF EXISTS ai_budget_millicents;
