-- migration-compat: expand

-- ADR-20261124075005 amendment 21: wake agentd's claim loop when a sandbox
-- session becomes claimable, instead of on its next poll (1 s). The row is
-- the truth; this is only a nudge, and agentd's poll stays the fallback for
-- the paths it does not cover (a fork's capture upload, an image or
-- template becoming ready). pg_notify folds identical notifications within
-- a transaction, so a batch create sends one.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION notify_sandbox_session_claimable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('sandbox_session_claimable', '');
    RETURN NULL;
END;
$$;

CREATE OR REPLACE TRIGGER sandbox_session_claimable_notify
    AFTER INSERT OR UPDATE OF state, resume_requested_at ON sandbox_sessions
    FOR EACH ROW
    WHEN (NEW.state = 'queued' OR (NEW.state = 'paused' AND NEW.resume_requested_at IS NOT NULL))
    EXECUTE FUNCTION notify_sandbox_session_claimable();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_session_claimable_notify ON sandbox_sessions;
DROP FUNCTION IF EXISTS notify_sandbox_session_claimable();
-- +goose StatementEnd
