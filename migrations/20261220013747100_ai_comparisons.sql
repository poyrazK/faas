-- migration-compat: expand
-- ADR-20261217151500.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS outbound_ai_comparisons (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    route_id uuid NOT NULL REFERENCES outbound_ai_routes(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    state text NOT NULL CHECK (state IN ('planning','ready','pending','running','done','failed')),
    request jsonb,
    result jsonb
);
CREATE INDEX IF NOT EXISTS outbound_ai_comparisons_route ON outbound_ai_comparisons(route_id,created_at);
CREATE INDEX IF NOT EXISTS outbound_ai_comparisons_queue ON outbound_ai_comparisons(state,created_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE outbound_ai_comparisons;
