-- filename: 20261217093213020_release_database_switch_health.sql
-- migration-compat: expand
-- The catalog phase describes the binding move. An activated switch cannot
-- be unwound even if its subsequent serving check fails.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches
  ADD COLUMN IF NOT EXISTS health_status text NOT NULL DEFAULT '';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT FROM pg_constraint WHERE conrelid = 'release_database_switches'::regclass
          AND conname = 'release_database_switches_health_check'
    ) THEN
        ALTER TABLE release_database_switches
            ADD CONSTRAINT release_database_switches_health_check CHECK (
    health_status = '' OR
    (activated_at IS NOT NULL AND (
      (health_status = 'checking' AND phase = 'resuming') OR
      (health_status IN ('passed','skipped') AND phase = 'completed') OR
      (health_status = 'failed' AND phase = 'completed' AND failure_code <> '')
    ))
  ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches DROP COLUMN health_status;
