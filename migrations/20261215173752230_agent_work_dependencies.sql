-- filename: 20261215173752230_agent_work_dependencies.sql
-- migration-compat: expand
-- ADR-20261215125900. Admit one native job, then release that same row.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Preserve a later operation set when replaying this expansion.
DO $operations$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='agent_result_calls'::regclass
                 AND conname='agent_result_calls_operation_check'
                 AND pg_get_constraintdef(oid) LIKE '%''cancel_work''%') THEN
    ALTER TABLE agent_result_calls
        DROP CONSTRAINT IF EXISTS agent_result_calls_operation_check,
        ADD CONSTRAINT agent_result_calls_operation_check CHECK
          (operation IN ('wait_for_results','cancel_batch','replay_work','replay_failed_batch','cancel_work')) NOT VALID;
  END IF;
END $operations$;

-- Keep the original order even if a prerequisite's receipt is later swept.
-- Missing evidence must never silently reduce the set of prerequisites.
CREATE TABLE IF NOT EXISTS agent_work_dependencies (
    message_id uuid PRIMARY KEY REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    prerequisite_ids uuid[] NOT NULL CHECK (cardinality(prerequisite_ids) BETWEEN 1 AND 16),
    remaining_ids uuid[] NOT NULL,
    expires_at timestamptz NOT NULL,
    CHECK (NOT (message_id=ANY(prerequisite_ids)) AND remaining_ids <@ prerequisite_ids)
);
CREATE INDEX IF NOT EXISTS agent_work_dependencies_remaining_idx ON agent_work_dependencies USING gin(remaining_ids);
CREATE INDEX IF NOT EXISTS agent_work_dependencies_expiry_idx ON agent_work_dependencies(expires_at,message_id)
    WHERE cardinality(remaining_ids)>0;

-- A native ack and a hosted worker completion use this same transition.
-- Lock children in a stable order. Concurrent parent completions remove
-- their own IDs from the latest row, avoiding a missed final wake-up.
CREATE OR REPLACE FUNCTION release_agent_work_dependencies() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    job agent_work_dependencies%ROWTYPE;
BEGIN
    FOR job IN SELECT * FROM agent_work_dependencies
        WHERE remaining_ids @> ARRAY[NEW.id] ORDER BY message_id FOR UPDATE
    LOOP
        UPDATE agent_work_dependencies SET remaining_ids=array_remove(remaining_ids,NEW.id)
            WHERE message_id=job.message_id RETURNING * INTO job;
        IF cardinality(job.remaining_ids)=0 THEN
            IF job.expires_at<=clock_timestamp() OR EXISTS (
                SELECT 1 FROM agent_work_items w JOIN agent_queue_calls c ON c.id=w.producer_id
                JOIN agent_callback_revocations v ON v.endpoint_id=c.endpoint_id AND v.thread_id=c.thread_id
                WHERE (w.message_id=job.message_id OR w.message_id=ANY(job.prerequisite_ids))
                AND v.revoked_at>=c.issued_at
            ) THEN
                UPDATE invocations SET state='cancelled',completed_at=clock_timestamp()
                    WHERE id=job.message_id AND state='pending' AND source='queue';
            ELSE
                UPDATE invocations SET due_at=clock_timestamp()
                    WHERE id=job.message_id AND state='pending' AND source='queue'
                    AND account_id=NEW.account_id AND app_id=NEW.app_id AND queue_binding_id=NEW.queue_binding_id;
            END IF;
        END IF;
    END LOOP;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER release_agent_work_dependencies AFTER UPDATE OF state ON invocations
    FOR EACH ROW WHEN (OLD.source='queue' AND OLD.queue_binding_id IS NOT NULL
       AND NEW.state='completed' AND OLD.state IS DISTINCT FROM NEW.state)
    EXECUTE FUNCTION release_agent_work_dependencies();

-- Losing the receipt for a held job must not turn it into an ordinary job.
CREATE OR REPLACE FUNCTION discard_held_agent_work() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE invocations SET state='cancelled',completed_at=clock_timestamp()
        WHERE id=OLD.message_id AND state='pending' AND source='queue';
    RETURN OLD;
END $$;
CREATE OR REPLACE TRIGGER discard_held_agent_work AFTER DELETE ON agent_work_dependencies
    FOR EACH ROW WHEN (cardinality(OLD.remaining_ids)>0)
    EXECUTE FUNCTION discard_held_agent_work();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS release_agent_work_dependencies ON invocations;
DROP FUNCTION IF EXISTS release_agent_work_dependencies();
DELETE FROM agent_work_dependencies WHERE cardinality(remaining_ids)>0;
DROP TRIGGER IF EXISTS discard_held_agent_work ON agent_work_dependencies;
DROP FUNCTION IF EXISTS discard_held_agent_work();
DROP TABLE IF EXISTS agent_work_dependencies;
ALTER TABLE agent_result_calls
    DROP CONSTRAINT agent_result_calls_operation_check,
    ADD CONSTRAINT agent_result_calls_operation_check CHECK
      (operation IN ('wait_for_results','cancel_batch','replay_work','replay_failed_batch')) NOT VALID;
