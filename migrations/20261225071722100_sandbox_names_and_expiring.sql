-- filename: 20261225071722100_sandbox_names_and_expiring.sql
-- migration-compat: expand

-- Sandbox names and the expiry warning (ADR-20261224200000). A later
-- migration makes a name unique among the account's open sessions.
-- expiring_at is the end agentd last warned about.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS name text;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS expiring_at timestamptz;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS expiring_reason text;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_expiring_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.expiring', jsonb_build_object(
        'sandbox_id', NEW.id, 'name', NEW.name, 'labels', NEW.labels, 'kind', NEW.kind,
        'reason', NEW.expiring_reason, 'expires_at', NEW.expiring_at));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_sessions_expiring_event
AFTER UPDATE OF expiring_at ON sandbox_sessions
FOR EACH ROW WHEN (NEW.expiring_at IS NOT NULL AND NEW.expiring_at IS DISTINCT FROM OLD.expiring_at)
EXECUTE FUNCTION publish_sandbox_expiring_event();

-- +goose Down
-- The columns stay: a session's name is customer data.
DROP TRIGGER IF EXISTS sandbox_sessions_expiring_event ON sandbox_sessions;
DROP FUNCTION IF EXISTS publish_sandbox_expiring_event();
