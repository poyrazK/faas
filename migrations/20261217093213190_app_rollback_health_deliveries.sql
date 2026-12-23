-- migration-compat: expand
-- +goose Up

-- Delivery can outlive the receipt worker or a subsequent recheck. The
-- consumer validates the target again. Enqueuing under a receipt lock must
-- not take an owning app or deployment lock through foreign keys.
CREATE TABLE IF NOT EXISTS app_rollback_health_deliveries (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    deployment_id uuid NOT NULL,
    source text NOT NULL CHECK (source IN ('rollback', 'database_switch')),
    healthy boolean NOT NULL,
    observed_at timestamptz NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS app_rollback_health_deliveries_due_idx ON app_rollback_health_deliveries (available_at, id);

-- +goose Down
DROP TABLE IF EXISTS app_rollback_health_deliveries;
