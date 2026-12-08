-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_handler_retry_selections (
    id uuid PRIMARY KEY,
    batch_id uuid NOT NULL REFERENCES release_event_routing_retry_batches(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    actor_account_id uuid NOT NULL,
    idempotency_key uuid NOT NULL,
    selection_sha256 text NOT NULL,
    confirmed_access jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (batch_id, actor_account_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_selections_latest_idx
    ON release_event_routing_handler_retry_selections(batch_id, created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS release_event_routing_handler_retry_selection_items (
    selection_id uuid NOT NULL REFERENCES release_event_routing_handler_retry_selections(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position BETWEEN 0 AND 99),
    accepted_at timestamptz NOT NULL,
    routing_generation bigint NOT NULL CHECK (routing_generation > 0),
    invocation_id uuid NOT NULL,
    invocation_created_at timestamptz NOT NULL,
    replay_generation bigint NOT NULL CHECK (replay_generation >= 0),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','waiting','queued','already_linked','skipped')),
    reason text NOT NULL DEFAULT '' CHECK (reason IN ('','attempt_changed','authorization_changed','target_unavailable')),
    replay_invocation_id uuid,
    next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    contended_attempts integer NOT NULL DEFAULT 0 CHECK (contended_attempts >= 0),
    PRIMARY KEY (selection_id, position)
);

CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_items_due_idx
    ON release_event_routing_handler_retry_selection_items(next_attempt_at, selection_id, position)
    WHERE state IN ('pending','waiting');

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE release_event_routing_handler_retry_selection_items;
DROP TABLE release_event_routing_handler_retry_selections;
