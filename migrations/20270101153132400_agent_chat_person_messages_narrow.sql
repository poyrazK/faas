-- filename: 20270101153132400_agent_chat_person_messages_narrow.sql
-- migration-compat: expand
-- ADR-20270101104445: drops the CHECKs that refuse a person's messages. 20270101153132200 added the
-- ones that replace them, and 20270101153132300 validated those.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversation_messages
    DROP CONSTRAINT IF EXISTS agent_conversation_messages_role_check,
    DROP CONSTRAINT IF EXISTS agent_conversation_messages_reply_check;

-- +goose Down
-- A person's messages stay with the conversation, so the wider checks do too.
SELECT 1;
