-- filename: 20261213194411200_postgres_database_task_logins_validate.sql
-- migration-compat: expand
-- Validates the login CHECK that 20261213194411100 added NOT VALID, in its
-- own transaction, so the scan runs under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE postgres_database_tasks VALIDATE CONSTRAINT postgres_database_tasks_login_chk;

-- +goose Down
-- Nothing to undo: a validated constraint is dropped with its column by the
-- previous migration's Down.
SELECT 1;
