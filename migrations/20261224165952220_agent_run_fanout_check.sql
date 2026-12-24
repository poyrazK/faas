-- filename: 20261224165952220_agent_run_fanout_check.sql
-- migration-compat: expand

-- +goose Up
-- Validates the CHECK of 20261224161950636; it reads agent_versions without
-- blocking writes.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_fanout_check;

-- +goose Down
SELECT 1;
