-- filename: 20270101131616200_agent_conversation_edits_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224213000 amendment 8: checks the rows from before the
-- constraint. VALIDATE lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_conversation_messages VALIDATE CONSTRAINT agent_conversation_messages_replaces_check;

-- +goose Down
SELECT 1;
