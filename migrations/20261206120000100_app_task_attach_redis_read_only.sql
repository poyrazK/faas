-- filename: 20261206120000100_app_task_attach_redis_read_only.sql
-- migration-compat: expand
-- A `gregale redis connect --read-only` session (ADR-20261116192126
-- amendment 6) is an interactive app task whose connections to managed
-- caches the service proxy holds to read commands. The flag lives on the
-- session's attach record, which is inserted with its task. Older apids
-- insert without the column and get full sessions, as before.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_task_attach_sessions ADD COLUMN IF NOT EXISTS redis_read_only boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_task_attach_sessions DROP COLUMN IF EXISTS redis_read_only;
