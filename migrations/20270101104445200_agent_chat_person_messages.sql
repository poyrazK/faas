-- filename: 20270101104445200_agent_chat_person_messages.sql
-- migration-compat: expand
-- ADR-20270101104445: a conversation holds what a person of the seller's wrote, and
-- account receivers may name the event of a chat that asks for one. The CHECKs
-- are added NOT VALID, the next migration validates them, and the one after
-- drops the narrow ones.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- author is the name the customer reads on a person's message.
ALTER TABLE agent_conversation_messages ADD COLUMN IF NOT EXISTS author text;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_conversation_messages'::regclass AND conname = 'agent_conversation_messages_role_v2_check') THEN
        ALTER TABLE agent_conversation_messages
            ADD CONSTRAINT agent_conversation_messages_role_v2_check CHECK (role IN ('user', 'assistant', 'person')
                AND (role = 'person') = (author IS NOT NULL) AND (author IS NULL OR char_length(author) BETWEEN 1 AND 60)) NOT VALID,
            ADD CONSTRAINT agent_conversation_messages_reply_v2_check CHECK (role = 'user'
                OR (role = 'assistant' AND run_id IS NOT NULL AND dedupe_key IS NULL AND error_code IS NULL)
                OR (role = 'person' AND run_id IS NULL AND error_code IS NULL)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_chat.person_requested' IN definition) = 0 THEN
        widened := replace(definition, '''agent_charge.disputed''::text',
            '''agent_charge.disputed''::text, ''agent_chat.person_requested''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd

-- +goose Down
-- A person's messages stay with the conversation, so the wider checks do too.
SELECT 1;
