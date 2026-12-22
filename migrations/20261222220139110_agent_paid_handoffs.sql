-- filename: 20261222220139110_agent_paid_handoffs.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3c: paid handoffs to agents in other accounts.
-- A handoff to a priced skill snapshots the card's price when offered and
-- reserves it against the mission budget and the allowance's monthly
-- limit. Completion records a charge (20261222220139120), which the
-- receiving app's consumer statements bill as a fixed-price line to the
-- calling organization's consumer (20261222220139130). 20261222220139140
-- validates the checks and builds the open-price index.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_allowances
    ADD COLUMN IF NOT EXISTS monthly_limit_cents bigint NOT NULL DEFAULT 0
        CHECK (monthly_limit_cents BETWEEN 0 AND 10000000);
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS skill text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS price_cents bigint NOT NULL DEFAULT 0;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_price_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_price_check
        -- An outbound A2A task (slice 5c, recipient 'a2a:<name>') carries its
        -- allowance's estimate, with or without a skill.
        CHECK (price_cents BETWEEN 0 AND 100000 AND (price_cents = 0 OR (listing_id IS NOT NULL AND skill <> '')
               OR (listing_id IS NULL AND recipient_account_id IS NULL AND starts_with(recipient_app, 'a2a:')))) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_price_check,
    DROP COLUMN IF EXISTS price_cents,
    DROP COLUMN IF EXISTS skill;
ALTER TABLE agent_allowances DROP COLUMN IF EXISTS monthly_limit_cents;
-- +goose StatementEnd
