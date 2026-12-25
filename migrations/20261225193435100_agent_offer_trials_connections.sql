-- filename: 20261225193435100_agent_offer_trials_connections.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 8: an offer names the provider accounts its
-- agent works on and how many runs each customer gets free. The next
-- migration validates the checks and drops the ones they replace. Every
-- statement commits on its own, so no lock is held while the next is awaited.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- connections holds [{"provider","scopes"}].
ALTER TABLE agent_offer_revisions
    ADD COLUMN IF NOT EXISTS trial_runs integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS connections json;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_offer_revisions'::regclass AND conname = 'agent_offer_revisions_trial_runs_check') THEN
        ALTER TABLE agent_offer_revisions ADD CONSTRAINT agent_offer_revisions_trial_runs_check
            CHECK (trial_runs BETWEEN 0 AND 1000) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_offer_revisions'::regclass AND conname = 'agent_offer_revisions_connections_check') THEN
        ALTER TABLE agent_offer_revisions ADD CONSTRAINT agent_offer_revisions_connections_check
            CHECK (json_typeof(connections) = 'array' AND octet_length(connections::text) <= 8192) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- Set when a run is admitted: it is one of the customer's free ones, so it
-- charges nothing whatever its offer says.
ALTER TABLE agent_run_charge_queue ADD COLUMN IF NOT EXISTS trial boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_charges'::regclass AND conname = 'agent_run_charges_reason_v2_chk') THEN
        ALTER TABLE agent_run_charges ADD CONSTRAINT agent_run_charges_reason_v2_chk
            CHECK (reason IN ('succeeded', 'included', 'trial', 'not_succeeded', 'unsuccessful', 'platform_fault')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_page_sessions'::regclass AND conname = 'agent_page_sessions_scopes_v2_chk') THEN
        ALTER TABLE agent_page_sessions ADD CONSTRAINT agent_page_sessions_scopes_v2_chk
            CHECK (scopes <@ ARRAY['platform_tenant:agents:read', 'platform_tenant:agents:run', 'platform_tenant:agents:approve',
                'platform_tenant:agents:keys', 'platform_tenant:agents:connect'] AND 'platform_tenant:agents:read' = ANY (scopes)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE agent_page_sessions DROP CONSTRAINT IF EXISTS agent_page_sessions_scopes_v2_chk;
ALTER TABLE agent_run_charges DROP CONSTRAINT IF EXISTS agent_run_charges_reason_v2_chk;
ALTER TABLE agent_run_charge_queue DROP COLUMN IF EXISTS trial;
ALTER TABLE agent_offer_revisions DROP COLUMN IF EXISTS connections, DROP COLUMN IF EXISTS trial_runs;
