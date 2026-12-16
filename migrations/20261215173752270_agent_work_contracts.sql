-- filename: 20261215173752270_agent_work_contracts.sql
-- migration-compat: expand
-- ADR-20261215160800. An output contract is immutable for the life of a job.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Preserve a later operation set when replaying this expansion.
DO $operations$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='agent_queue_calls'::regclass
                 AND conname='agent_queue_calls_operation_check'
                 AND pg_get_constraintdef(oid) LIKE '%''validate_work_output''%') THEN
    ALTER TABLE agent_queue_calls
        DROP CONSTRAINT IF EXISTS agent_queue_calls_operation_check,
        ADD CONSTRAINT agent_queue_calls_operation_check CHECK
          (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work',
                         'checkpoint_work','clear_work_checkpoint','publish_work_artifact','validate_work_output')) NOT VALID;
  END IF;
END $operations$;

CREATE TABLE IF NOT EXISTS agent_work_contracts (
    message_id uuid PRIMARY KEY REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    result_schema bytea CHECK (octet_length(result_schema) BETWEEN 1 AND 2048),
    required_artifacts text[] NOT NULL CHECK (cardinality(required_artifacts)<=4),
    checked_claim_id uuid,
    validation_errors bytea CHECK (octet_length(validation_errors) BETWEEN 1 AND 1792),
    CHECK (result_schema IS NOT NULL OR cardinality(required_artifacts)>0),
    CHECK (validation_errors IS NULL OR checked_claim_id IS NOT NULL)
);

-- A successful hosted completion first validates and writes the work
-- result in the same transaction. Plain acknowledgements, including
-- older hosts during rollout, cannot bypass that step.
CREATE OR REPLACE FUNCTION enforce_agent_work_contract() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_work_contracts k
               JOIN agent_work_items w ON w.message_id=k.message_id
               WHERE k.message_id=NEW.id AND w.finished_at IS NULL) THEN
        RAISE EXCEPTION 'agent work requires validated completion' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER enforce_agent_work_contract BEFORE UPDATE OF state ON invocations
    FOR EACH ROW WHEN (OLD.source='queue' AND OLD.state IS DISTINCT FROM NEW.state AND NEW.state='completed')
    EXECUTE FUNCTION enforce_agent_work_contract();

-- Expiring the submission must never silently turn a contracted job
-- into an ordinary job available to native consumers.
-- A later migration also expires dead letters. Never replace that
-- stronger trigger function when just this version is replayed.
DO $install$
BEGIN
  IF to_regprocedure('discard_agent_work_contract()') IS NULL THEN
    CREATE FUNCTION discard_agent_work_contract() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
        UPDATE invocations SET state='cancelled',completed_at=clock_timestamp(),
          lease_expires_at=NULL,instance_id=NULL WHERE id=OLD.message_id AND source='queue'
          AND state IN ('pending','dispatching') AND NOT quota_reserved AND work_policy_name IS NULL;
        RETURN OLD;
    END $$;
  END IF;
END $install$;
CREATE OR REPLACE TRIGGER discard_agent_work_contract AFTER DELETE ON agent_work_contracts
    FOR EACH ROW EXECUTE FUNCTION discard_agent_work_contract();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_work_contracts;
DROP TRIGGER IF EXISTS discard_agent_work_contract ON agent_work_contracts;
DROP FUNCTION IF EXISTS discard_agent_work_contract();
DROP TRIGGER IF EXISTS enforce_agent_work_contract ON invocations;
DROP FUNCTION IF EXISTS enforce_agent_work_contract();
DROP TABLE IF EXISTS agent_work_contracts;
ALTER TABLE agent_queue_calls
    DROP CONSTRAINT agent_queue_calls_operation_check,
    ADD CONSTRAINT agent_queue_calls_operation_check CHECK
      (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work',
                     'checkpoint_work','clear_work_checkpoint','publish_work_artifact')) NOT VALID;
