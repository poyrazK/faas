-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_restore_drills
    ADD COLUMN row_check_state jsonb,
    ADD CONSTRAINT managed_postgres_restore_drills_confirm_row_checks
        CHECK (status <> 'passed' OR row_check_state IS NULL OR
               (NOT (row_check_state ? 'definitions') AND row_check_state ? 'results' AND
                (row_check_state -> 'results') <> '[]'::jsonb)) NOT VALID;

-- +goose Down
ALTER TABLE managed_postgres_restore_drills
    DROP CONSTRAINT managed_postgres_restore_drills_confirm_row_checks,
    DROP COLUMN row_check_state;
