-- filename: 20261229164000200_sandbox_desktop_run_input_files_batches_validate.sql
-- migration-compat: expand
-- ADR-20261215080439 amendments 9 and 10: validates the CHECKs 20261229164000100 added,
-- each in its own transaction so the scan never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_desktop_runs VALIDATE CONSTRAINT sandbox_desktop_runs_input_files_check;

ALTER TABLE sandbox_browser_run_schedules VALIDATE CONSTRAINT sandbox_browser_run_schedules_kind_check;

ALTER TABLE sandbox_browser_run_batches VALIDATE CONSTRAINT sandbox_browser_run_batches_kind_check;

-- +goose Down
SELECT 1;
