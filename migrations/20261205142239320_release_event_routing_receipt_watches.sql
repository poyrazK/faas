-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_receipt_watches (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    incident_id uuid NOT NULL REFERENCES release_event_routing_incidents(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    outbox_id bigint NOT NULL,
    event_source text NOT NULL,
    event_id text NOT NULL,
    accepted_at timestamptz NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    next_check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    status text NOT NULL DEFAULT 'watching' CHECK (status IN (
        'watching','verified_delivery','eligible_for_recovery','receipt_expired','receipt_unavailable'
    )),
    finished_at timestamptz,
    UNIQUE (incident_id, event_source, event_id, accepted_at),
    CHECK ((status = 'watching') = (finished_at IS NULL))
);

CREATE INDEX IF NOT EXISTS release_event_routing_receipt_watches_due_idx
    ON release_event_routing_receipt_watches(next_check_at,id) WHERE status='watching';
CREATE INDEX IF NOT EXISTS release_event_routing_receipt_watches_account_idx
    ON release_event_routing_receipt_watches(account_id) WHERE status='watching';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE release_event_routing_receipt_watches;
