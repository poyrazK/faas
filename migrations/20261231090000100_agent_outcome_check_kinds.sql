-- filename: 20261231090000100_agent_outcome_check_kinds.sql
-- migration-compat: expand
-- ADR-20261225110748 step 3: an outcome check can also read an object of a
-- bucket or send a request to the app. The wider kind CHECK is validated
-- before the one it replaces is dropped.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_outcome_checks'::regclass AND conname = 'agent_run_outcome_checks_kind_v2_check') THEN
    ALTER TABLE agent_run_outcome_checks ADD CONSTRAINT agent_run_outcome_checks_kind_v2_check
      CHECK (kind IN ('sql', 'object', 'http')) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_run_outcome_checks VALIDATE CONSTRAINT agent_run_outcome_checks_kind_v2_check;
ALTER TABLE agent_run_outcome_checks DROP CONSTRAINT IF EXISTS agent_run_outcome_checks_kind_check;
COMMENT ON COLUMN agent_run_outcome_checks.params IS
    'ADR-20261225110748: the run''s values as the check uses them: the params of a statement, the key and start time of an object, or the path of a request; dropped when the check ends.';
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
-- Forward-only: keep recorded checks.
SELECT 1;
