-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_retry_batch_deliveries (
    batch_id uuid NOT NULL,
    position integer NOT NULL,
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    accepted_at timestamptz NOT NULL,
    routing_generation bigint NOT NULL CHECK (routing_generation > 0),
    routing_state text NOT NULL DEFAULT 'pending' CHECK (routing_state IN ('pending','failed','filtered','cancelled','enqueued')),
    routing_reason text NOT NULL DEFAULT '',
    invocation_id uuid,
    invocation_created_at timestamptz,
    replay_generation bigint,
    terminal_state text CHECK (terminal_state IN ('succeeded','failed','dead_lettered','expired','cancelled','superseded')),
    terminal_attempts integer,
    completed_at timestamptz,
    recorded_at timestamptz,
    PRIMARY KEY (batch_id,position),
    UNIQUE (job_id,outbox_id,routing_generation),
    FOREIGN KEY (batch_id,position) REFERENCES release_event_routing_retry_batch_items(batch_id,position) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS release_event_routing_retry_batch_delivery_inv_idx
    ON release_event_routing_retry_batch_deliveries(invocation_id,invocation_created_at,replay_generation)
    WHERE invocation_id IS NOT NULL AND terminal_state IS NULL;

CREATE OR REPLACE FUNCTION record_release_event_retry_batch_routing() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- A backfill cancellation can remove its recipient before settling the item.
    UPDATE release_event_routing_retry_batch_deliveries d
    SET routing_state=NEW.state,routing_reason=NEW.failure_code
    WHERE d.job_id=NEW.job_id AND d.outbox_id=NEW.outbox_id AND d.accepted_at=NEW.accepted_at
      AND d.routing_state='pending'
      AND (NEW.state='cancelled' OR EXISTS (
          SELECT 1 FROM event_replay_jobs j
          JOIN event_fanout_recipients r ON r.backfill_job_id=j.id AND r.subscription_id=j.subscription_id::text
          WHERE j.id=NEW.job_id AND r.outbox_id=NEW.outbox_id AND r.generation=d.routing_generation));
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_retry_batch_routing
    AFTER UPDATE OF state ON event_replay_job_items FOR EACH ROW
    WHEN (OLD.state IN ('pending','processing') AND NEW.state IN ('failed','filtered','cancelled','enqueued'))
    EXECUTE FUNCTION record_release_event_retry_batch_routing();

CREATE OR REPLACE FUNCTION capture_release_event_retry_batch_execution(inv invocations) RETURNS void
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

    UPDATE release_event_routing_retry_batch_deliveries d
    SET terminal_state=terminal,terminal_attempts=inv.attempts,completed_at=inv.completed_at,recorded_at=observed
    WHERE d.invocation_id=inv.id AND d.invocation_created_at=inv.created_at
      AND d.replay_generation=inv.replay_generation AND d.terminal_state IS NULL;
END;
$$;

CREATE OR REPLACE FUNCTION record_release_event_retry_batch_execution() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM capture_release_event_retry_batch_execution(OLD);
        RETURN OLD;
    END IF;
    IF OLD.replay_generation IS DISTINCT FROM NEW.replay_generation THEN
        PERFORM capture_release_event_retry_batch_execution(OLD);
    END IF;
    PERFORM capture_release_event_retry_batch_execution(NEW);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_retry_batch_execution
    AFTER UPDATE OF state, replay_generation, completed_at, outcome OR DELETE ON invocations
    FOR EACH ROW EXECUTE FUNCTION record_release_event_retry_batch_execution();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_retry_batch_execution ON invocations;
DROP FUNCTION record_release_event_retry_batch_execution();
DROP FUNCTION capture_release_event_retry_batch_execution(invocations);
DROP TRIGGER release_event_retry_batch_routing ON event_replay_job_items;
DROP FUNCTION record_release_event_retry_batch_routing();
DROP TABLE release_event_routing_retry_batch_deliveries;
