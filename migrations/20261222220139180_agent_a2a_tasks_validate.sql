-- filename: 20261222220139180_agent_a2a_tasks_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5a: validates agent_handoffs_a2a_check and
-- agent_handoffs_distinct_apps_check, then drops agent_handoffs_check1
-- (the unnamed sender <> recipient app check of 20261217122042040; the
-- expiry window before it is agent_handoffs_check), which the latter
-- replaces. A guard refuses to drop a check1 that is anything else. Builds the index ListTasks pages a consumer's tasks
-- with, without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_a2a_check;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_distinct_apps_check;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_a2a_input_check;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_a2a_remote_check;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_a2a_remote_fkey;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_check1'
            AND pg_get_constraintdef(oid) NOT LIKE '%sender_app_id <> recipient_app_id%') THEN
  RAISE EXCEPTION 'agent_handoffs_check1 is not the sender <> recipient app check';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_check1;

-- A failed concurrent build leaves an invalid index that IF NOT EXISTS
-- would keep; drop it so a rerun builds it again.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_handoffs_a2a_consumer_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_handoffs_a2a_consumer_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_handoffs_a2a_consumer_idx ON agent_handoffs (a2a_consumer_id, listing_id, created_at DESC, id DESC)
    WHERE a2a_consumer_id IS NOT NULL;

-- Slice 5c: the outbound tasks apid asks the outside agent about.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_handoffs_a2a_poll_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_handoffs_a2a_poll_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_handoffs_a2a_poll_idx ON agent_handoffs (a2a_poll_at)
    WHERE a2a_poll_at IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_handoffs_a2a_poll_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_handoffs_a2a_consumer_idx;
