-- filename: 20261204074402220_runtime_project_config_receipts.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- An instance observation embeds the wake ID. An older writer can replace the
-- base receipt for another wake without carrying forward the observation.
ALTER TABLE instance_runtime_config_receipts ADD COLUMN IF NOT EXISTS project_config jsonb;
ALTER TABLE snapshot_runtime_config_receipts ADD COLUMN IF NOT EXISTS project_config jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE snapshot_runtime_config_receipts DROP COLUMN project_config;
ALTER TABLE instance_runtime_config_receipts DROP COLUMN project_config;
