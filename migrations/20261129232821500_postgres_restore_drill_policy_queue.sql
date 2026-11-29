-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS managed_postgres_restore_drills_outstanding
    ON managed_postgres_restore_drills (policy_subject_id)
    WHERE step <> 'complete';

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP INDEX IF EXISTS managed_postgres_restore_drills_outstanding;
