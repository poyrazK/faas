-- filename: 20270101092000200_agent_version_egress.sql
-- migration-compat: expand

-- +goose Up
-- The new column locks its table briefly.
SET LOCAL lock_timeout = '5s';

-- ADR-20261226200000 §6: what a run of a version may reach, and the secret
-- group values its requests carry. NULL: the run has no network device.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS egress jsonb;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_egress_check') THEN
  ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_egress_check CHECK (egress IS NULL OR jsonb_typeof(egress) = 'object') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE agent_versions DROP COLUMN IF EXISTS egress;
