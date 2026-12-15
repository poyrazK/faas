-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_routing_handler_retry_selections
    ADD COLUMN IF NOT EXISTS parent_selection_id uuid,
    ADD COLUMN IF NOT EXISTS target_window_id uuid,
    ADD COLUMN IF NOT EXISTS target_deployment_id uuid;

-- Follow-ups use separate due times so pre-upgrade workers leave them queued.
ALTER TABLE release_event_routing_handler_retry_selection_items ADD COLUMN IF NOT EXISTS followup_due_at timestamptz;
ALTER TABLE release_event_routing_handler_retry_selection_notices ADD COLUMN IF NOT EXISTS followup_due_at timestamptz;
CREATE INDEX IF NOT EXISTS release_event_routing_handler_followup_due_idx
    ON release_event_routing_handler_retry_selection_items(followup_due_at, selection_id, position)
    WHERE followup_due_at IS NOT NULL AND state IN ('pending','waiting');
CREATE INDEX IF NOT EXISTS release_event_routing_handler_followup_notice_due_idx
    ON release_event_routing_handler_retry_selection_notices(followup_due_at, selection_id)
    WHERE followup_due_at IS NOT NULL AND processed_at IS NULL;

CREATE TABLE IF NOT EXISTS release_event_routing_handler_followup_replays (
    selection_id uuid NOT NULL,
    position integer NOT NULL,
    invocation_id uuid NOT NULL,
    invocation_created_at timestamptz NOT NULL,
    replay_generation bigint NOT NULL,
    terminal_state text CHECK (terminal_state IN ('succeeded','failed','dead_lettered','expired','cancelled','superseded')),
    terminal_attempts integer,
    completed_at timestamptz,
    recorded_at timestamptz,
    PRIMARY KEY (selection_id,position),
    FOREIGN KEY (selection_id,position)
        REFERENCES release_event_routing_handler_retry_selection_items(selection_id,position) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS release_event_routing_handler_followup_inv_idx
    ON release_event_routing_handler_followup_replays(invocation_id,invocation_created_at,replay_generation)
    WHERE terminal_state IS NULL;

CREATE OR REPLACE FUNCTION capture_release_event_routing_handler_followup_execution(inv invocations) RETURNS void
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
    UPDATE release_event_routing_handler_followup_replays r
    SET terminal_state=terminal,terminal_attempts=inv.attempts,completed_at=inv.completed_at,recorded_at=observed
    WHERE r.invocation_id=inv.id AND r.invocation_created_at=inv.created_at
      AND r.replay_generation=inv.replay_generation AND r.terminal_state IS NULL;
END;
$$;

CREATE OR REPLACE FUNCTION record_release_event_routing_handler_followup_execution() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM capture_release_event_routing_handler_followup_execution(OLD);
        RETURN OLD;
    END IF;
    IF OLD.replay_generation IS DISTINCT FROM NEW.replay_generation THEN
        PERFORM capture_release_event_routing_handler_followup_execution(OLD);
    END IF;
    PERFORM capture_release_event_routing_handler_followup_execution(NEW);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_handler_followup_execution
    AFTER UPDATE OF state, replay_generation, completed_at, outcome OR DELETE ON invocations
    FOR EACH ROW EXECUTE FUNCTION record_release_event_routing_handler_followup_execution();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_handler_followup_execution ON invocations;
DROP FUNCTION record_release_event_routing_handler_followup_execution();
DROP FUNCTION capture_release_event_routing_handler_followup_execution(invocations);
DROP TABLE release_event_routing_handler_followup_replays;
DROP INDEX release_event_routing_handler_followup_notice_due_idx;
DROP INDEX release_event_routing_handler_followup_due_idx;
ALTER TABLE release_event_routing_handler_retry_selection_notices DROP COLUMN followup_due_at;
ALTER TABLE release_event_routing_handler_retry_selection_items DROP COLUMN followup_due_at;
ALTER TABLE release_event_routing_handler_retry_selections
    DROP COLUMN target_deployment_id,
    DROP COLUMN target_window_id,
    DROP COLUMN parent_selection_id;
-- +goose StatementEnd
