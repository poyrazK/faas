-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_retry_batch_handler_replays (
    batch_id uuid NOT NULL,
    position integer NOT NULL,
    invocation_id uuid NOT NULL,
    invocation_created_at timestamptz NOT NULL,
    replay_generation bigint NOT NULL,
    terminal_state text CHECK (terminal_state IN ('succeeded','failed','dead_lettered','expired','cancelled','superseded')),
    terminal_attempts integer,
    completed_at timestamptz,
    recorded_at timestamptz,
    PRIMARY KEY (batch_id,position),
    FOREIGN KEY (batch_id,position) REFERENCES release_event_routing_retry_batch_deliveries(batch_id,position) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS release_event_routing_retry_batch_handler_replay_inv_idx
    ON release_event_routing_retry_batch_handler_replays(invocation_id,invocation_created_at,replay_generation)
    WHERE terminal_state IS NULL;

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
    UPDATE release_event_routing_retry_batch_handler_replays r
    SET terminal_state=terminal,terminal_attempts=inv.attempts,completed_at=inv.completed_at,recorded_at=observed
    WHERE r.invocation_id=inv.id AND r.invocation_created_at=inv.created_at
      AND r.replay_generation=inv.replay_generation AND r.terminal_state IS NULL;
END;
$$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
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

DROP TABLE release_event_routing_retry_batch_handler_replays;
-- +goose StatementEnd
