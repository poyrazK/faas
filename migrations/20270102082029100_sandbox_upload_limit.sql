-- filename: 20270102082029100_sandbox_upload_limit.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20270101090000: how much a web sandbox session may send to the internet,
-- and how much it has. upload_limit_mb is the limit in force, the lower of the
-- session's own and its named policy's; agentd writes what the node counted.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS upload_limit_mb integer,
    ADD COLUMN IF NOT EXISTS own_upload_limit_mb integer,
    ADD COLUMN IF NOT EXISTS upload_sent_bytes bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS upload_limit_reached_at timestamptz;
COMMENT ON COLUMN sandbox_sessions.upload_limit_mb IS
    'ADR-20270101090000 the most the session may send to the internet, in MiB; null is no limit.';
-- Refusals past a session's log are counted by minute. not_allowed is how many
-- of them were connections the session may not make, which alerts count, and
-- not ones refused because it was only busy.
ALTER TABLE sandbox_traffic
    ADD COLUMN IF NOT EXISTS not_allowed bigint NOT NULL DEFAULT 0;
ALTER TABLE sandbox_network_policies
    ADD COLUMN IF NOT EXISTS upload_limit_mb integer;
-- The next but one migration validates it.
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_network_policies'::regclass AND conname = 'sandbox_network_policies_upload_limit_mb_check') THEN
        ALTER TABLE sandbox_network_policies
            ADD CONSTRAINT sandbox_network_policies_upload_limit_mb_check CHECK (upload_limit_mb > 0) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- The account's choice of when to hear of a session's refused connections;
-- no row is the default. apid is the only writer.
CREATE TABLE IF NOT EXISTS sandbox_network_alerts (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    refusals   integer NOT NULL CHECK (refusals BETWEEN 0 AND 1000),
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE sandbox_network_alerts IS
    'ADR-20270101090000 refused connections in ten minutes that publish sandbox.connections_refused; 0 is off.';
-- refusals_alert is the event's data, set with the time it was published.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS refusals_alerted_at timestamptz,
    ADD COLUMN IF NOT EXISTS refusals_alert jsonb;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_upload_limit_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.upload_limit_reached', jsonb_build_object(
        'sandbox_id', NEW.id, 'name', NEW.name, 'labels', NEW.labels, 'kind', NEW.kind,
        'upload_limit_mb', NEW.upload_limit_mb, 'sent_bytes', NEW.upload_sent_bytes));
    RETURN NULL;
END;
$$;
CREATE OR REPLACE FUNCTION publish_sandbox_refusals_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.connections_refused', jsonb_build_object(
        'sandbox_id', NEW.id, 'name', NEW.name, 'labels', NEW.labels, 'kind', NEW.kind) || coalesce(NEW.refusals_alert, '{}'::jsonb));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_sessions_upload_limit_event
AFTER UPDATE OF upload_limit_reached_at ON sandbox_sessions
FOR EACH ROW WHEN (NEW.upload_limit_reached_at IS NOT NULL AND OLD.upload_limit_reached_at IS NULL)
EXECUTE FUNCTION publish_sandbox_upload_limit_event();
CREATE OR REPLACE TRIGGER sandbox_sessions_refusals_event
AFTER UPDATE OF refusals_alerted_at ON sandbox_sessions
FOR EACH ROW WHEN (NEW.refusals_alerted_at IS NOT NULL AND NEW.refusals_alerted_at IS DISTINCT FROM OLD.refusals_alerted_at)
EXECUTE FUNCTION publish_sandbox_refusals_event();

-- +goose Down
DROP TRIGGER IF EXISTS sandbox_sessions_refusals_event ON sandbox_sessions;
DROP TRIGGER IF EXISTS sandbox_sessions_upload_limit_event ON sandbox_sessions;
DROP FUNCTION IF EXISTS publish_sandbox_refusals_event();
DROP FUNCTION IF EXISTS publish_sandbox_upload_limit_event();
DROP TABLE IF EXISTS sandbox_network_alerts;
ALTER TABLE sandbox_network_policies DROP COLUMN IF EXISTS upload_limit_mb;
ALTER TABLE sandbox_traffic DROP COLUMN IF EXISTS not_allowed;
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS refusals_alert,
    DROP COLUMN IF EXISTS refusals_alerted_at,
    DROP COLUMN IF EXISTS upload_limit_reached_at,
    DROP COLUMN IF EXISTS upload_sent_bytes,
    DROP COLUMN IF EXISTS own_upload_limit_mb,
    DROP COLUMN IF EXISTS upload_limit_mb;
