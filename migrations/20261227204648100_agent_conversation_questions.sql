-- filename: 20261227204648100_agent_conversation_questions.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261224213000 amendment 5: activity is the tool the turn's newest model
-- call asked for; question is what the agent asked with gregale_ask_user. The
-- reply takes the question when the turn succeeds.
ALTER TABLE agent_conversation_drafts
    ADD COLUMN IF NOT EXISTS activity text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS question jsonb;
ALTER TABLE agent_conversation_messages
    ADD COLUMN IF NOT EXISTS question jsonb;

ALTER TABLE agent_conversation_drafts ADD CONSTRAINT agent_conversation_drafts_activity_check
    CHECK (octet_length(activity) <= 128) NOT VALID;
ALTER TABLE agent_conversation_drafts ADD CONSTRAINT agent_conversation_drafts_question_check
    CHECK (question IS NULL OR (jsonb_typeof(question) = 'object' AND octet_length(question::text) <= 32768)) NOT VALID;
ALTER TABLE agent_conversation_messages ADD CONSTRAINT agent_conversation_messages_question_check
    CHECK (question IS NULL OR (role = 'assistant' AND jsonb_typeof(question) = 'object' AND octet_length(question::text) <= 32768)) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversation_messages DROP COLUMN IF EXISTS question;
ALTER TABLE agent_conversation_drafts DROP COLUMN IF EXISTS question, DROP COLUMN IF EXISTS activity;
