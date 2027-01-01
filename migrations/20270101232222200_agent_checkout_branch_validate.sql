-- filename: 20270101232222200_agent_checkout_branch_validate.sql
-- migration-compat: expand
-- ADR-20261231160000 §1: validate the check that 20270101232222100 added.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_checkout_revision_chk;

-- +goose Down
SELECT 1;
