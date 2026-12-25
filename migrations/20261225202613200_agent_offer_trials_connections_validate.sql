-- filename: 20261225202613200_agent_offer_trials_connections_validate.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 8: validates the wider checks of
-- 20261225202613100 and drops the ones they replace.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_trial_runs_check;
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_connections_check;
ALTER TABLE agent_run_charges VALIDATE CONSTRAINT agent_run_charges_reason_v2_chk;
ALTER TABLE agent_run_charges DROP CONSTRAINT IF EXISTS agent_run_charges_reason_check;
ALTER TABLE agent_page_sessions VALIDATE CONSTRAINT agent_page_sessions_scopes_v2_chk;
ALTER TABLE agent_page_sessions DROP CONSTRAINT IF EXISTS agent_page_sessions_scopes_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_charges'::regclass AND conname = 'agent_run_charges_reason_check') THEN
        ALTER TABLE agent_run_charges ADD CONSTRAINT agent_run_charges_reason_check
            CHECK (reason IN ('succeeded', 'included', 'not_succeeded', 'unsuccessful', 'platform_fault')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_page_sessions'::regclass AND conname = 'agent_page_sessions_scopes_check') THEN
        ALTER TABLE agent_page_sessions ADD CONSTRAINT agent_page_sessions_scopes_check
            CHECK (scopes <@ ARRAY['platform_tenant:agents:read', 'platform_tenant:agents:run', 'platform_tenant:agents:approve',
                'platform_tenant:agents:keys'] AND 'platform_tenant:agents:read' = ANY (scopes)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
