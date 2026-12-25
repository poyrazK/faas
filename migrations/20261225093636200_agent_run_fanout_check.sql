-- filename: 20261225093636200_agent_run_fanout_check.sql
-- migration-compat: expand

-- +goose Up
-- Validates the CHECK of 20261225093636100; it reads agent_versions without
-- blocking writes.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_fanout_check;

-- +goose Down
SELECT 1;
