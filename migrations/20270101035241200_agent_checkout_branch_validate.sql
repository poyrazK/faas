-- filename: 20270101035241200_agent_checkout_branch_validate.sql
-- migration-compat: expand
-- ADR-20261231160000 §1: validate the check that 20270101035241100 added.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_checkout_revision_chk;

-- +goose Down
SELECT 1;
