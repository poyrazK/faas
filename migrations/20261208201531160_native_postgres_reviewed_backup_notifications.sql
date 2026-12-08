-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_reviewed_backup_notifications (
    plan_id uuid PRIMARY KEY REFERENCES native_postgres_reviewed_backup_first_runs(plan_id) ON DELETE CASCADE,
    email_status text NOT NULL DEFAULT 'queued' CHECK (email_status IN ('queued', 'sent', 'failed', 'skipped')),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    attempts smallint NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 7),
    sent_at timestamptz,
    CHECK ((email_status = 'sent') = (sent_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS native_postgres_reviewed_backup_notifications_due_idx
    ON native_postgres_reviewed_backup_notifications (available_at, plan_id)
    WHERE email_status = 'queued';

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_reviewed_backup_notifications;
