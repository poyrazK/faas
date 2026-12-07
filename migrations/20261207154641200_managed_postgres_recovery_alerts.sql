-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_recovery_alert_policies (
    source_database_id uuid PRIMARY KEY REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    org_id uuid,
    max_age_seconds integer NOT NULL CHECK (max_age_seconds BETWEEN 300 AND 2592000),
    blocked_after_seconds integer NOT NULL CHECK (blocked_after_seconds BETWEEN 60 AND 86400),
    enabled_at timestamptz NOT NULL,
    evaluate_at timestamptz NOT NULL,
    blocked_since timestamptz,
    blocked_schedule_id uuid,
    blocked_due_at timestamptz
);

CREATE INDEX IF NOT EXISTS managed_postgres_recovery_alert_policies_due
    ON managed_postgres_recovery_alert_policies (evaluate_at, source_database_id);

CREATE TABLE IF NOT EXISTS managed_postgres_recovery_alerts (
    id uuid PRIMARY KEY,
    source_database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    org_id uuid,
    source_backend_id text NOT NULL,
    source_backend_fingerprint text NOT NULL,
    source_resource_id text NOT NULL,
    condition text NOT NULL CHECK (condition IN ('failed', 'stale', 'blocked')),
    code text NOT NULL,
    next_action text NOT NULL,
    run_id uuid,
    last_success_at timestamptz,
    opened_at timestamptz NOT NULL,
    resolved_at timestamptz,
    resolution text NOT NULL DEFAULT '' CHECK (resolution IN ('', 'verified', 'condition_cleared', 'source_changed', 'monitoring_disabled')),
    email_status text NOT NULL DEFAULT 'pending' CHECK (email_status IN ('pending', 'sent', 'skipped', 'failed')),
    available_at timestamptz NOT NULL,
    attempts smallint NOT NULL DEFAULT 0,
    lease_token uuid
);

CREATE UNIQUE INDEX IF NOT EXISTS managed_postgres_recovery_alerts_open
    ON managed_postgres_recovery_alerts (source_database_id, account_id, org_id, condition)
    NULLS NOT DISTINCT WHERE resolved_at IS NULL;

CREATE INDEX IF NOT EXISTS managed_postgres_recovery_alerts_delivery
    ON managed_postgres_recovery_alerts (available_at, id) WHERE email_status = 'pending';

CREATE INDEX IF NOT EXISTS managed_postgres_recovery_alerts_history
    ON managed_postgres_recovery_alerts (source_database_id, opened_at DESC, id DESC);

-- +goose Down
DROP TABLE managed_postgres_recovery_alerts;
DROP TABLE managed_postgres_recovery_alert_policies;
