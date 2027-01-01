-- filename: 20261231120408100_agent_offer_failed_checks.sql
-- migration-compat: expand
-- ADR-20261230092924: a seller says for each offer whether a run that fails
-- its outcome checks is charged for what it used. NULL is an offer from
-- before, which follows charge_failed_runs. A per-run price may then hold
-- usage prices too, for those runs only. The wider CHECK is added NOT VALID
-- under a new name and validated before the old one goes. Every step commits
-- on its own and is guarded, so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE agent_offer_revisions ADD COLUMN IF NOT EXISTS charge_failed_checks boolean;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_offer_revisions'::regclass AND conname = 'agent_offer_revisions_pricing_v2_check') THEN
  ALTER TABLE agent_offer_revisions ADD CONSTRAINT agent_offer_revisions_pricing_v2_check CHECK (CASE pricing_model
   WHEN 'usage' THEN price_millicents = 0
   ELSE NOT charge_failed_runs AND (COALESCE(charge_failed_checks, false)
        OR (ai_markup_basis_points = 0 AND compute_millicents_per_gb_hour = 0)) END) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_pricing_v2_check;
ALTER TABLE agent_offer_revisions DROP CONSTRAINT IF EXISTS agent_offer_revisions_pricing_check;
RESET lock_timeout;

-- +goose Down
-- The column and the wider CHECK stay: revisions that use them may exist, and
-- a run already started is charged by its revision.
SELECT 1;
