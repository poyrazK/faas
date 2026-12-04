-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_recoveries (
    job_id uuid PRIMARY KEY REFERENCES event_replay_jobs(id) ON DELETE CASCADE,
    incident_id uuid NOT NULL,
    selection_sha256 text NOT NULL UNIQUE CHECK (selection_sha256 ~ '^[a-f0-9]{64}$')
);
CREATE INDEX IF NOT EXISTS release_event_routing_recoveries_incident_idx
    ON release_event_routing_recoveries(incident_id);

-- The incident association survives publisher history deletion while a
-- replay job is retained. Require proof from the worker that admits it.
CREATE OR REPLACE FUNCTION guard_release_event_routing_recovery() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM release_event_routing_recoveries r WHERE r.job_id = NEW.job_id)
       AND current_setting('faas.routing_recovery_admission', true)
           IS DISTINCT FROM (NEW.job_id::text || ':' || NEW.outbox_id::text) THEN
        RAISE EXCEPTION 'routing incident recovery requires current route evidence'
            USING ERRCODE = '23514', CONSTRAINT = 'routing_recovery_admission_required';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER guard_release_event_routing_recovery
    BEFORE UPDATE OF state ON event_replay_job_items
    FOR EACH ROW WHEN (NEW.state = 'enqueued' AND OLD.state IS DISTINCT FROM NEW.state)
    EXECUTE FUNCTION guard_release_event_routing_recovery();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER guard_release_event_routing_recovery ON event_replay_job_items;
DROP FUNCTION guard_release_event_routing_recovery();
DROP TABLE release_event_routing_recoveries;
-- +goose StatementEnd
