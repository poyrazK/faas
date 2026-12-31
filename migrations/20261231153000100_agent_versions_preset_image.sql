-- filename: 20261231153000100_agent_versions_preset_image.sql
-- migration-compat: expand
-- ADR-20261231150500 step 1: an agent version may name a harness preset and
-- an image of its own; the preset then runs in the image. The wider CHECK is
-- validated before the one it replaces is dropped.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_harness_v2_check') THEN
    ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_harness_v2_check
      CHECK (harness_preset IS NOT NULL OR harness_image IS NOT NULL) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_harness_v2_check;
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_harness_check;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
-- Forward-only: versions may name both.
SELECT 1;
