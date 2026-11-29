-- filename: 20261129162328300_route_monitor_regression_shadow.sql
-- migration-compat: expand
-- The column is added bare (a constant default needs no rewrite); its check
-- is added NOT VALID and validated in its own transaction.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE route_monitors ADD COLUMN IF NOT EXISTS regression_shadow jsonb NOT NULL DEFAULT '{}'::jsonb;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'route_monitors'::regclass AND conname = 'route_monitors_regression_shadow_chk') THEN
  ALTER TABLE route_monitors ADD CONSTRAINT route_monitors_regression_shadow_chk
    CHECK (jsonb_typeof(regression_shadow) = 'object' AND octet_length(regression_shadow::text) <= 32768) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE route_monitors VALIDATE CONSTRAINT route_monitors_regression_shadow_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE route_monitors DROP COLUMN IF EXISTS regression_shadow;
RESET lock_timeout;
