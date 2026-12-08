-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_reviewed_backup_recovery_webhooks (
    plan_id uuid PRIMARY KEY REFERENCES native_postgres_reviewed_backup_recoveries(plan_id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    app_slug text NOT NULL,
    webhook_id uuid NOT NULL,
    receiver_sha256 bytea NOT NULL CHECK (octet_length(receiver_sha256) = 32),
    available_at timestamptz NOT NULL DEFAULT now(),
    delivery_id uuid UNIQUE,
    skipped boolean NOT NULL DEFAULT false,
    CHECK (NOT skipped OR delivery_id IS NULL)
);

CREATE INDEX IF NOT EXISTS native_postgres_reviewed_backup_recovery_webhooks_due_idx
    ON native_postgres_reviewed_backup_recovery_webhooks (available_at, plan_id)
    WHERE delivery_id IS NULL AND NOT skipped;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_reviewed_backup_recovery_webhooks;
