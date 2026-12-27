-- filename: 20261227145927200_agent_offer_files_chat_validate.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 9: validates the checks of
-- 20261227145927100 and drops the one it replaces.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_files_check;
ALTER TABLE agent_offers VALIDATE CONSTRAINT agent_offers_managed_version_check;
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_offer_check;
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_chat_pricing_check;
ALTER TABLE agent_run_charges VALIDATE CONSTRAINT agent_run_charges_reason_v3_chk;
ALTER TABLE agent_run_charges DROP CONSTRAINT IF EXISTS agent_run_charges_reason_v2_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_charges'::regclass AND conname = 'agent_run_charges_reason_v2_chk') THEN
        ALTER TABLE agent_run_charges ADD CONSTRAINT agent_run_charges_reason_v2_chk
            CHECK (reason IN ('succeeded', 'included', 'trial', 'not_succeeded', 'unsuccessful', 'platform_fault')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
