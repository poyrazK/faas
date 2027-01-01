-- filename: 20270101221655100_web_agent_services.sql
-- migration-compat: expand
-- ADR-20261223163000 decision 18: services whose actions an agent uses. They
-- are not part of settings, so that restoring earlier settings never brings
-- back a service whose key is gone.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE web_agents ADD COLUMN IF NOT EXISTS services jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE web_agents DROP COLUMN IF EXISTS services;
