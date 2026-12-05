-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_deferred_retries (
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    generation bigint NOT NULL CHECK (generation > 0),
    accepted_at timestamptz NOT NULL,
    confirmed_access jsonb NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','queued','stopped')),
    reason text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    -- Unexpected failures in a row; the worker backs off on each.
    failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    contended_attempts integer NOT NULL DEFAULT 0 CHECK (contended_attempts >= 0),
    PRIMARY KEY (job_id,outbox_id,generation),
    FOREIGN KEY (job_id,outbox_id) REFERENCES event_replay_job_items(job_id,outbox_id) ON DELETE CASCADE,
    CHECK ((state='stopped') = (reason<>''))
);

CREATE INDEX IF NOT EXISTS release_event_routing_deferred_retries_due_idx
    ON release_event_routing_deferred_retries(next_attempt_at,job_id,outbox_id,generation) WHERE state='waiting';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE release_event_routing_deferred_retries;
