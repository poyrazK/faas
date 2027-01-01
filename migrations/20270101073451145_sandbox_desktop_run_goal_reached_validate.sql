-- filename: 20270101073451145_sandbox_desktop_run_goal_reached_validate.sql
-- migration-compat: expand
-- ADR-20261215080439 amendment 12: validates the CHECK 20270101073059293 added, in its
-- own transaction so the scan never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_desktop_runs VALIDATE CONSTRAINT sandbox_desktop_runs_goal_problem_check;

-- +goose Down
SELECT 1;
