-- filename: 20261229073511200_agent_conversation_files_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversations VALIDATE CONSTRAINT agent_conversations_ai_budget_check;

-- +goose Down
SELECT 1;
