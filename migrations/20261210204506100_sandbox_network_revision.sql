-- filename: 20261210204506100_sandbox_network_revision.sql
-- migration-compat: expand

-- +goose Up
-- New columns on sandbox_sessions with constant defaults, added without
-- rewriting rows; their CHECK is NOT VALID, so adding it locks
-- sandbox_sessions briefly without scanning it. 20261210204506200 validates
-- it.
SET LOCAL lock_timeout = '5s';
-- ADR-20261210094342 §3: a running session's network policy can change.
-- apid bumps network_revision with each change; agentd records the revision
-- the session's VM runs in network_applied_revision, and whether the VM's
-- node applies live updates in network_live_update.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_applied_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_live_update boolean NOT NULL DEFAULT false;
-- network_credentials_update: whether the running VM is registered with the
-- agent egress gateway, so a change can give it brokered credentials.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_credentials_update boolean NOT NULL DEFAULT false;
-- network_live_lease: the lease that recorded the two flags above. They hold
-- only while it is the session's lease, so an agentd that claims the session
-- without recording them (one from before live updates) never inherits them.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_live_lease text;
-- +goose StatementBegin
DO $network$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_network_revision_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_network_revision_check
      CHECK (network_revision >= 0 AND network_applied_revision >= 0 AND network_applied_revision <= network_revision) NOT VALID;
  END IF;
END
$network$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.network_revision IS
    'ADR-20261210094342 the session''s network policy revision; apid bumps it with each PATCH /v1/sandboxes/{id}/network.';
COMMENT ON COLUMN sandbox_sessions.network_applied_revision IS
    'ADR-20261210094342 the network revision the session''s VM runs, recorded by agentd.';
COMMENT ON COLUMN sandbox_sessions.network_live_update IS
    'ADR-20261210094342 whether the running VM''s node applies live network updates, recorded by agentd at boot.';
COMMENT ON COLUMN sandbox_sessions.network_credentials_update IS
    'ADR-20261210094342 whether the running VM can take brokered credentials in a live update, recorded by agentd at boot.';
COMMENT ON COLUMN sandbox_sessions.network_live_lease IS
    'ADR-20261210094342 the lease token that recorded network_live_update and network_credentials_update; they hold only under it.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_live_lease;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_credentials_update;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_live_update;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_applied_revision;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_revision;
