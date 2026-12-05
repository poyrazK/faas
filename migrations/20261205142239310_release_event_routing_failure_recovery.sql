-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE event_replay_job_items ADD COLUMN IF NOT EXISTS routing_failure_history_id bigint;

CREATE OR REPLACE FUNCTION guard_release_event_routing_recovery() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM release_event_routing_recoveries r WHERE r.job_id = NEW.job_id)
       AND current_setting('faas.routing_recovery_admission', true)
           IS DISTINCT FROM (NEW.job_id::text || ':' || NEW.outbox_id::text) THEN
        RAISE EXCEPTION 'routing incident recovery requires current route evidence'
            USING ERRCODE = '23514', CONSTRAINT = 'routing_recovery_admission_required';
    END IF;
    IF NEW.routing_failure_history_id IS NOT NULL
       AND current_setting('faas.routing_recovery_failure_admission', true)
           IS DISTINCT FROM (NEW.job_id::text || ':' || NEW.outbox_id::text || ':' || NEW.routing_failure_history_id::text) THEN
        RAISE EXCEPTION 'routing incident recovery requires current pre-enqueue failure evidence'
            USING ERRCODE = '23514', CONSTRAINT = 'routing_recovery_failure_admission_required';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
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
ALTER TABLE event_replay_job_items DROP COLUMN routing_failure_history_id;
-- +goose StatementEnd
