-- filename: 20261228043124200_agent_conversation_questions_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224213000 amendment 5: checks the rows from before the
-- constraints. VALIDATE lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_conversation_drafts VALIDATE CONSTRAINT agent_conversation_drafts_activity_check;
ALTER TABLE agent_conversation_drafts VALIDATE CONSTRAINT agent_conversation_drafts_question_check;
ALTER TABLE agent_conversation_messages VALIDATE CONSTRAINT agent_conversation_messages_question_check;

-- +goose Down
SELECT 1;
