-- migration-compat: expand

-- ADR-20261124075005 amendment 21: wake agentd's claim loop when a sandbox
-- session becomes claimable, instead of on its next poll (1 s). The row is
-- the truth; this is only a nudge, and agentd's poll stays the fallback for
-- the paths it does not cover (a fork's capture upload, an image or
-- template becoming ready, a retry delay ending). pg_notify folds identical
-- notifications within a transaction, so a batch create sends one.
--
-- A session a claim hands back (starting -> queued when schedd has no room,
-- resuming -> paused) sends nothing: woken at once, the replicas would claim
-- and requeue it as fast as the round trips allow while the nodes are full.
-- The poll paces those retries, as before. A paused session whose retry
-- waits (resume_not_before) is not claimable yet, so it sends nothing either.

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

-- An INSERT trigger's WHEN cannot name OLD, so a new row and a changed one
-- have a trigger each.
CREATE OR REPLACE TRIGGER sandbox_session_claimable_notify
    AFTER INSERT ON sandbox_sessions
    FOR EACH ROW
    WHEN (NEW.state = 'queued')
    EXECUTE FUNCTION notify_sandbox_session_claimable();

CREATE OR REPLACE TRIGGER sandbox_session_claimable_update_notify
    AFTER UPDATE OF state, resume_requested_at ON sandbox_sessions
    FOR EACH ROW
    WHEN (OLD.state NOT IN ('starting', 'resuming')
          AND (NEW.state = 'queued' AND OLD.state <> 'queued'
               OR NEW.state = 'paused' AND NEW.resume_requested_at IS NOT NULL
                  AND (OLD.state <> 'paused' OR OLD.resume_requested_at IS NULL)
                  AND (NEW.resume_not_before IS NULL OR NEW.resume_not_before <= now())))
    EXECUTE FUNCTION notify_sandbox_session_claimable();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_session_claimable_update_notify ON sandbox_sessions;
DROP TRIGGER IF EXISTS sandbox_session_claimable_notify ON sandbox_sessions;
DROP FUNCTION IF EXISTS notify_sandbox_session_claimable();
-- +goose StatementEnd
