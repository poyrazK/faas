-- filename: 20261222132013070_agent_handoff_cross_account.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3a: a cross-account handoff records the
-- receiving account, the listing and allowance that admitted it, and holds
-- that keep it from the receiver until a person approves. The check is
-- NOT VALID here; 20261222132013080 validates it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS recipient_account_id uuid,
    ADD COLUMN IF NOT EXISTS listing_id uuid,
    ADD COLUMN IF NOT EXISTS allowance_id uuid,
    ADD COLUMN IF NOT EXISTS holds text[] NOT NULL DEFAULT '{}';
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_cross_account_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_cross_account_check
        CHECK (holds <@ ARRAY['caller','receiver']::text[]
               -- An A2A task (slice 5a) has a listing but no allowance or
               -- recipient account; agent_handoffs_a2a_check covers it.
               AND (recipient_account_id IS NULL OR (listing_id IS NOT NULL AND allowance_id IS NOT NULL))
               AND (allowance_id IS NULL OR recipient_account_id IS NOT NULL)
               -- An outbound A2A task (slice 5c) waits only for the caller,
               -- an inbound one under manual accept (slice 5d) only for the
               -- receiver; the a2a checks keep each to its own.
               AND (cardinality(holds) = 0 OR recipient_account_id IS NOT NULL OR holds = ARRAY['caller']::text[]
                    OR holds = ARRAY['receiver']::text[])) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM agent_handoffs WHERE recipient_account_id IS NOT NULL;
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_cross_account_check,
    DROP COLUMN IF EXISTS recipient_account_id,
    DROP COLUMN IF EXISTS listing_id,
    DROP COLUMN IF EXISTS allowance_id,
    DROP COLUMN IF EXISTS holds;
-- +goose StatementEnd
