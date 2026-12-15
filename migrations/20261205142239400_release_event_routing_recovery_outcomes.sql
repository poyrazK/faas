-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Keep the first terminal outcome and its delivery receipt for the life of the item.
-- The earlier handler-only queue stays readable during a rolling upgrade.
CREATE TABLE IF NOT EXISTS release_event_routing_recovery_outcomes (
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    watch_id uuid NOT NULL REFERENCES release_event_routing_receipt_watches(id) ON DELETE CASCADE,
    stage text NOT NULL CHECK (stage IN ('routing','handler')),
    outcome text NOT NULL,
    routing_reason text NOT NULL DEFAULT '',
    attempts integer NOT NULL CHECK (attempts >= 0),
    completed_at timestamptz,
    recorded_at timestamptz NOT NULL,
    processed_at timestamptz,
    PRIMARY KEY (job_id, outbox_id),
    FOREIGN KEY (job_id, outbox_id) REFERENCES event_replay_job_items(job_id, outbox_id) ON DELETE CASCADE,
    CHECK ((stage='routing' AND outcome IN ('failed','cancelled','expired','filtered') AND routing_reason<>'')
        OR (stage='handler' AND outcome IN ('succeeded','failed','dead_lettered','expired','cancelled','superseded') AND routing_reason=''))
);

CREATE INDEX IF NOT EXISTS release_event_routing_recovery_outcomes_due_idx
    ON release_event_routing_recovery_outcomes(recorded_at, job_id, outbox_id) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS release_event_routing_recovery_outcomes_watch_idx
    ON release_event_routing_recovery_outcomes(watch_id);

CREATE OR REPLACE FUNCTION capture_watched_routing_recovery_outcome(uuid, bigint, text, text, text, integer, timestamptz, timestamptz)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO release_event_routing_recovery_outcomes(job_id,outbox_id,watch_id,stage,outcome,routing_reason,attempts,completed_at,recorded_at)
    SELECT $1,$2,w.id,$3,$4,$5,$6,$7,$8
    FROM release_event_routing_recoveries r
    JOIN release_event_routing_incidents incident ON incident.id=r.incident_id
    JOIN event_replay_jobs j ON j.id=r.job_id AND j.release_event_window_id=incident.window_id
    JOIN event_replay_job_items i ON i.job_id=j.id AND i.outbox_id=$2
    JOIN release_event_routing_receipt_watches w ON w.incident_id=r.incident_id AND w.account_id=j.account_id
        AND w.outbox_id=i.outbox_id AND w.event_source=i.event_source AND w.event_id=i.event_id AND w.accepted_at=i.accepted_at
    WHERE r.job_id=$1 AND w.status='eligible_for_recovery' AND w.started_at<=j.created_at
    ON CONFLICT (job_id,outbox_id) DO NOTHING;
$$;

CREATE OR REPLACE FUNCTION queue_release_event_routing_recovery_notice() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM capture_watched_routing_recovery_outcome(NEW.job_id,NEW.outbox_id,'handler',NEW.terminal_state,'',
        NEW.attempts,NEW.completed_at,NEW.recorded_at);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION capture_release_event_routing_item_outcome() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    result text := NEW.state;
    reason text := NULLIF(NEW.failure_code,'');
BEGIN
    IF NEW.state='cancelled' THEN
        SELECT j.state INTO result FROM event_replay_jobs j WHERE j.id=NEW.job_id AND j.state IN ('cancelled','expired','failed');
        result := COALESCE(result,'cancelled');
        reason := 'backfill_' || result;
    ELSIF NEW.state='failed' AND NEW.failure_code='delivery_expired' THEN
        result := 'expired';
    END IF;
    PERFORM capture_watched_routing_recovery_outcome(NEW.job_id,NEW.outbox_id,'routing',result,
        COALESCE(reason,'routing_' || result),NEW.attempts,NEW.updated_at,NEW.updated_at);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_routing_item_outcome
    AFTER UPDATE OF state,retryable ON event_replay_job_items FOR EACH ROW
    WHEN ((OLD.state IS DISTINCT FROM NEW.state OR OLD.retryable IS DISTINCT FROM NEW.retryable)
        AND (NEW.state IN ('cancelled','filtered') OR (NEW.state='failed' AND NOT NEW.retryable)))
    EXECUTE FUNCTION capture_release_event_routing_item_outcome();

CREATE OR REPLACE FUNCTION capture_ended_release_event_routing_outcomes() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- A stopped backfill closes the retry path for previously retryable items.
    PERFORM capture_watched_routing_recovery_outcome(NEW.id,i.outbox_id,'routing',NEW.state,
        'backfill_' || NEW.state,i.attempts,NEW.completed_at,NEW.updated_at)
    FROM event_replay_job_items i WHERE i.job_id=NEW.id AND i.state='failed' AND i.retryable;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_routing_ended_job_outcomes
    AFTER UPDATE OF state ON event_replay_jobs FOR EACH ROW
    WHEN (OLD.state='running' AND NEW.state IN ('cancelled','expired','failed') AND NEW.release_event_window_id IS NOT NULL)
    EXECUTE FUNCTION capture_ended_release_event_routing_outcomes();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_routing_ended_job_outcomes ON event_replay_jobs;
DROP FUNCTION capture_ended_release_event_routing_outcomes();
DROP TRIGGER release_event_routing_item_outcome ON event_replay_job_items;
DROP FUNCTION capture_release_event_routing_item_outcome();

CREATE OR REPLACE FUNCTION queue_release_event_routing_recovery_notice() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO release_event_routing_recovery_notices(job_id, outbox_id, watch_id)
    SELECT NEW.job_id, NEW.outbox_id, w.id
    FROM release_event_routing_recoveries r
    JOIN release_event_routing_incidents incident ON incident.id=r.incident_id
    JOIN event_replay_jobs j ON j.id=r.job_id AND j.release_event_window_id=incident.window_id
    JOIN event_replay_job_items i ON i.job_id=j.id AND i.outbox_id=NEW.outbox_id
    JOIN release_event_routing_receipt_watches w ON w.incident_id=r.incident_id AND w.account_id=j.account_id
        AND w.outbox_id=i.outbox_id AND w.event_source=i.event_source AND w.event_id=i.event_id AND w.accepted_at=i.accepted_at
    WHERE r.job_id=NEW.job_id AND w.status='eligible_for_recovery' AND w.started_at<=j.created_at
    ON CONFLICT (job_id, outbox_id) DO NOTHING;
    RETURN NEW;
END;
$$;

DROP FUNCTION capture_watched_routing_recovery_outcome(uuid,bigint,text,text,text,integer,timestamptz,timestamptz);
DROP TABLE release_event_routing_recovery_outcomes;
-- +goose StatementEnd
