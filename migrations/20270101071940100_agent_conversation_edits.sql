-- filename: 20270101071940100_agent_conversation_edits.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261224213000 amendment 8: a user's message can take the place of the
-- last one. replaces is the first message it replaced, and replaced_by the
-- message that took a message's place, which is out of the conversation then.
ALTER TABLE agent_conversation_messages
    ADD COLUMN IF NOT EXISTS replaces bigint,
    ADD COLUMN IF NOT EXISTS replaced_by bigint;

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_conversation_messages'::regclass AND conname = 'agent_conversation_messages_replaces_check') THEN
        ALTER TABLE agent_conversation_messages ADD CONSTRAINT agent_conversation_messages_replaces_check
            CHECK ((replaces IS NULL OR (role = 'user' AND replaces < seq)) AND (replaced_by IS NULL OR replaced_by > seq)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversation_messages DROP COLUMN IF EXISTS replaced_by, DROP COLUMN IF EXISTS replaces;
