-- filename: 20261220192609200_execution_start_path_validate.sql
-- migration-compat: expand
-- ADR-171 amendment 6: validates the start_path check 20261220192609100
-- added NOT VALID, in its own transaction so writes are not blocked.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE executions VALIDATE CONSTRAINT executions_start_path_check;

-- +goose Down
SET lock_timeout = '5s';
SELECT 1;
