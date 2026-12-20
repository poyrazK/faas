-- filename: 20261220120000100_agent_a2a_tasks.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5a: an inbound A2A task is a handoff offered by
-- an API consumer of the receiving app, under the app's live listing. The
-- caller is either a Gregale account (a2a_caller_account; its consumer is
-- 'gregale-account:<id>') or the app's own consumer key. The record is the
-- receiving account's: account_id is the receiver, the sender columns name
-- the receiving app and its handoffs endpoint (they reference apps and
-- endpoints), with sender_thread 'a2a' and sender_call '<consumer>:<A2A
-- messageId>', so a retried SendMessage is the same task through the
-- existing unique key. agent_handoffs_check1 (sender app <> recipient app;
-- agent_handoffs_check is the expiry window)
-- is replaced by agent_handoffs_distinct_apps_check, which exempts A2A
-- tasks. 20261220120000200 validates both checks, drops the old one and
-- builds the list index.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS a2a_consumer_id uuid,
    ADD COLUMN IF NOT EXISTS a2a_caller_account uuid,
    ADD COLUMN IF NOT EXISTS a2a_context_id text NOT NULL DEFAULT '';
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_check CHECK (
      (a2a_consumer_id IS NULL AND a2a_caller_account IS NULL AND a2a_context_id = ''
        AND (listing_id IS NULL) = (allowance_id IS NULL))
      OR (a2a_consumer_id IS NOT NULL AND listing_id IS NOT NULL AND allowance_id IS NULL AND recipient_account_id IS NULL
        AND cardinality(holds) = 0 AND sender_thread = 'a2a' AND sender_app_id = recipient_app_id
        AND sender_endpoint = recipient_endpoint AND starts_with(sender_call, a2a_consumer_id::text || ':')
        AND char_length(a2a_context_id) BETWEEN 1 AND 128)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_distinct_apps_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_distinct_apps_check
        CHECK (sender_app_id <> recipient_app_id OR a2a_consumer_id IS NOT NULL) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_handoffs WHERE a2a_consumer_id IS NOT NULL;
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_check1') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_check1 CHECK (sender_app_id <> recipient_app_id);
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_distinct_apps_check,
    DROP COLUMN IF EXISTS a2a_context_id,
    DROP COLUMN IF EXISTS a2a_caller_account,
    DROP COLUMN IF EXISTS a2a_consumer_id;
