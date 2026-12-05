-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_recovery_notices (
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    watch_id uuid NOT NULL REFERENCES release_event_routing_receipt_watches(id) ON DELETE CASCADE,
    queued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (job_id, outbox_id),
    FOREIGN KEY (job_id, outbox_id) REFERENCES release_event_recovery_executions(job_id, outbox_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS release_event_routing_recovery_notices_due_idx
    ON release_event_routing_recovery_notices(queued_at, job_id, outbox_id);
CREATE INDEX IF NOT EXISTS release_event_routing_recovery_notices_watch_idx
    ON release_event_routing_recovery_notices(watch_id);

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

CREATE OR REPLACE TRIGGER release_event_routing_recovery_notice
    AFTER UPDATE OF recorded_at ON release_event_recovery_executions
    FOR EACH ROW WHEN (OLD.recorded_at IS NULL AND NEW.recorded_at IS NOT NULL)
    EXECUTE FUNCTION queue_release_event_routing_recovery_notice();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_routing_recovery_notice ON release_event_recovery_executions;
DROP FUNCTION queue_release_event_routing_recovery_notice();
DROP TABLE release_event_routing_recovery_notices;
-- +goose StatementEnd
