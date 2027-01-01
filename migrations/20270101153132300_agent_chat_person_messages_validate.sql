-- filename: 20270101153132300_agent_chat_person_messages_validate.sql
-- migration-compat: expand
-- Validates the CHECKs 20270101153132200 added, in a later transaction, so the scans do
-- not hold that one's locks.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversation_messages VALIDATE CONSTRAINT agent_conversation_messages_role_v2_check;
ALTER TABLE agent_conversation_messages VALIDATE CONSTRAINT agent_conversation_messages_reply_v2_check;
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
