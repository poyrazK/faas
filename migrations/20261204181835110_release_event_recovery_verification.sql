-- migration-compat: expand
-- filename: 20261204181835110_release_event_recovery_verification.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE event_replay_jobs ADD COLUMN IF NOT EXISTS release_event_window_id uuid
    REFERENCES release_event_windows(id) ON DELETE SET NULL;

-- Keep the original admission identity even after the invocation and receipt are pruned.
CREATE TABLE IF NOT EXISTS release_event_recovery_executions (
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    invocation_id uuid NOT NULL,
    invocation_created_at timestamptz NOT NULL,
    replay_generation bigint NOT NULL CHECK (replay_generation >= 0),
    terminal_state text CHECK (terminal_state IN ('succeeded','failed','dead_lettered','expired','cancelled','superseded')),
    attempts integer CHECK (attempts >= 0),
    completed_at timestamptz,
    recorded_at timestamptz,
    PRIMARY KEY (job_id, outbox_id),
    FOREIGN KEY (job_id, outbox_id) REFERENCES event_replay_job_items(job_id, outbox_id) ON DELETE CASCADE,
    CHECK ((terminal_state IS NULL) = (recorded_at IS NULL) AND (terminal_state IS NULL) = (attempts IS NULL)),
    CHECK (recorded_at IS NULL OR recorded_at >= invocation_created_at),
    CHECK (completed_at IS NULL OR (recorded_at IS NOT NULL AND completed_at BETWEEN invocation_created_at AND recorded_at))
);

CREATE INDEX IF NOT EXISTS release_event_recovery_execution_pending_idx
    ON release_event_recovery_executions(invocation_id, invocation_created_at, replay_generation)
    WHERE terminal_state IS NULL;

CREATE OR REPLACE FUNCTION capture_release_event_recovery_result(inv invocations) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    observed timestamptz := clock_timestamp();
    terminal text := CASE inv.state WHEN 'completed' THEN 'succeeded' WHEN 'failed' THEN 'failed'
        WHEN 'dead_letter' THEN 'dead_lettered' WHEN 'expired' THEN 'expired'
        WHEN 'cancelled' THEN 'cancelled' WHEN 'superseded' THEN 'superseded' END;
BEGIN
    IF terminal IS NULL OR inv.outcome = 'uncertain' OR inv.created_at > observed
        OR inv.completed_at > observed OR inv.completed_at < inv.created_at THEN
        RETURN;
    END IF;

    UPDATE release_event_recovery_executions e
    SET terminal_state = terminal, attempts = inv.attempts, completed_at = inv.completed_at, recorded_at = observed
    FROM event_replay_jobs j
    WHERE e.job_id = j.id AND j.account_id = inv.account_id AND j.app_id = inv.app_id
      AND e.invocation_id = inv.id AND e.invocation_created_at = inv.created_at
      AND e.replay_generation = inv.replay_generation AND e.terminal_state IS NULL;
END;
$$;

CREATE OR REPLACE FUNCTION record_release_event_recovery_result() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM capture_release_event_recovery_result(OLD);
        RETURN OLD;
    END IF;
    IF OLD.replay_generation IS DISTINCT FROM NEW.replay_generation THEN
        PERFORM capture_release_event_recovery_result(OLD);
    END IF;
    PERFORM capture_release_event_recovery_result(NEW);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_recovery_result
    AFTER UPDATE OF state, replay_generation, completed_at, outcome OR DELETE ON invocations
    FOR EACH ROW EXECUTE FUNCTION record_release_event_recovery_result();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_recovery_result ON invocations;
DROP FUNCTION record_release_event_recovery_result();
DROP FUNCTION capture_release_event_recovery_result(invocations);
DROP TABLE release_event_recovery_executions;
ALTER TABLE event_replay_jobs DROP COLUMN release_event_window_id;
-- +goose StatementEnd
