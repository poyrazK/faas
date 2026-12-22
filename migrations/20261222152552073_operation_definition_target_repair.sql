-- filename: 20261222152552073_operation_definition_target_repair.sql
-- migration-compat: expand
-- Migration 20261001015241186 was edited after databases had applied it
-- (#3968 -> #4296) and it only adds customer_operation_definition_target when
-- the name is missing. A database that ran the first version keeps a check
-- that wants spec.workflow as an object, so every workflow Operation
-- definition is refused there (production, 2026-12-20). The v2 check carries
-- the rule the code has had since #4296 and replaces the old name everywhere.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'customer_operation_definitions'::regclass
      AND conname = 'customer_operation_definition_target_v2') THEN
    ALTER TABLE customer_operation_definitions ADD CONSTRAINT customer_operation_definition_target_v2 CHECK ((
        (NOT (spec ? 'workflow') AND workflow_snapshot IS NULL)
        OR (
            jsonb_typeof(spec->'workflow') = 'string'
            AND spec->>'workflow' <> ''
            AND jsonb_typeof(workflow_snapshot) = 'object'
            AND workflow_snapshot->>'name' = spec->>'workflow'
            AND jsonb_typeof(workflow_snapshot->'steps') = 'array'
        )
    ) IS TRUE) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE customer_operation_definitions VALIDATE CONSTRAINT customer_operation_definition_target_v2;

ALTER TABLE customer_operation_definitions DROP CONSTRAINT IF EXISTS customer_operation_definition_target;

-- +goose Down
SET lock_timeout = '5s';
-- The old name is not restored: its rule differed between databases.
ALTER TABLE customer_operation_definitions DROP CONSTRAINT IF EXISTS customer_operation_definition_target_v2;
