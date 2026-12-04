-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_retry_batches (
    id uuid PRIMARY KEY,
    incident_id uuid NOT NULL REFERENCES release_event_routing_incidents(id) ON DELETE CASCADE,
    actor_account_id uuid NOT NULL,
    idempotency_key uuid NOT NULL,
    selection_sha256 text NOT NULL,
    confirmed_access jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (incident_id,actor_account_id,idempotency_key)
);

CREATE INDEX IF NOT EXISTS release_event_routing_retry_batches_incident_idx
    ON release_event_routing_retry_batches(incident_id,created_at DESC,id DESC);

CREATE TABLE IF NOT EXISTS release_event_routing_retry_batch_items (
    batch_id uuid NOT NULL REFERENCES release_event_routing_retry_batches(id) ON DELETE CASCADE,
    position integer NOT NULL,
    job_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    generation bigint NOT NULL,
    accepted_at timestamptz NOT NULL,
    event_source text,
    event_id text,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','waiting','queued','stopped')),
    reason text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    -- Unexpected failures in a row; the worker backs off on each.
    failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    contended_attempts integer NOT NULL DEFAULT 0 CHECK (contended_attempts >= 0),
    PRIMARY KEY (batch_id,position),
    CHECK ((state='stopped') = (reason<>''))
);

CREATE INDEX IF NOT EXISTS release_event_routing_retry_batch_items_due_idx
    ON release_event_routing_retry_batch_items(next_attempt_at,batch_id,position) WHERE state IN ('pending','waiting');

CREATE INDEX IF NOT EXISTS release_event_routing_retry_batch_items_active_attempt_idx
    ON release_event_routing_retry_batch_items(job_id,outbox_id,generation) WHERE state IN ('pending','waiting');

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE release_event_routing_retry_batch_items;
DROP TABLE release_event_routing_retry_batches;
