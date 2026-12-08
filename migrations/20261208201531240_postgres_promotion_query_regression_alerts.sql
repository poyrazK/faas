-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_postgres_promotion_alert_policies (
    environment_id uuid PRIMARY KEY REFERENCES project_postgres_capture_policies(environment_id) ON DELETE CASCADE,
    binding_id uuid NOT NULL,
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL,
    webhook_id uuid NOT NULL,
    receiver_sha256 bytea NOT NULL CHECK (octet_length(receiver_sha256) = 32),
    min_latency_increase_percent integer NOT NULL CHECK (min_latency_increase_percent BETWEEN 20 AND 10000),
    min_added_execution_ms_per_minute integer NOT NULL CHECK (min_added_execution_ms_per_minute BETWEEN 1 AND 1000000000),
    enabled_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS project_postgres_promotion_alerts (
    promotion_id uuid PRIMARY KEY REFERENCES project_postgres_promotion_captures(promotion_id) ON DELETE CASCADE,
    policy_revision uuid NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'not_triggered', 'skipped', 'queued')),
    code text NOT NULL,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    delivery_id uuid UNIQUE,
    CHECK ((status = 'queued') = (delivery_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS project_postgres_promotion_alerts_due_idx
    ON project_postgres_promotion_alerts (available_at, promotion_id) WHERE status = 'pending';

-- +goose Down
DROP TABLE project_postgres_promotion_alerts;
DROP TABLE project_postgres_promotion_alert_policies;
