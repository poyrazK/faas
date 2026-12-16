-- filename: 20261215173752210_agent_work_checkpoints.sql
-- migration-compat: expand
-- ADR-20261215113800. One versioned resume point per agent submission.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_queue_calls
    DROP CONSTRAINT agent_queue_calls_operation_check,
    ADD CONSTRAINT agent_queue_calls_operation_check CHECK
      (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work',
                     'checkpoint_work','clear_work_checkpoint')) NOT VALID;

CREATE TABLE agent_work_checkpoints (
    message_id uuid PRIMARY KEY REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    version bigint NOT NULL CHECK (version>0),
    state_data bytea,
    completed integer NOT NULL,
    total integer NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((state_data IS NULL AND completed=0 AND total=0) OR
           (state_data IS NOT NULL AND octet_length(state_data) BETWEEN 1 AND 2048
            AND total>0 AND completed BETWEEN 0 AND total))
);

-- Native consumers also settle agent submissions. Keep a resume point on
-- retry and on replayable failures, even across changes of worker thread.
CREATE FUNCTION discard_agent_work_checkpoint() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM agent_work_checkpoints WHERE message_id=NEW.id;
    RETURN NEW;
END $$;
CREATE TRIGGER discard_agent_work_checkpoint AFTER UPDATE OF state ON invocations
    FOR EACH ROW WHEN (OLD.source='queue' AND OLD.queue_binding_id IS NOT NULL
      AND NEW.state IS DISTINCT FROM OLD.state
      AND NEW.state IN ('completed','cancelled','expired','superseded'))
    EXECUTE FUNCTION discard_agent_work_checkpoint();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS discard_agent_work_checkpoint ON invocations;
DROP FUNCTION IF EXISTS discard_agent_work_checkpoint();
DROP TABLE IF EXISTS agent_work_checkpoints;
ALTER TABLE agent_queue_calls
    DROP CONSTRAINT agent_queue_calls_operation_check,
    ADD CONSTRAINT agent_queue_calls_operation_check CHECK
      (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work')) NOT VALID;
