-- filename: 20270101090500300_agent_conversation_visitors.sql
-- migration-compat: expand
-- ADR-20261231165000: a conversation of somebody who has not signed in takes
-- none of the places customers have. apid writes it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversations ADD COLUMN IF NOT EXISTS visitor boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversations DROP COLUMN IF EXISTS visitor;
