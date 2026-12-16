-- filename: 20261215173752190_agent_work_recovery.sql
-- migration-compat: expand
-- ADR-20261215085200. Recovery stays inside the producer's queue transaction.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Preserve a later operation set when replaying this expansion.
DO $operations$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='agent_result_calls'::regclass
                 AND conname='agent_result_calls_operation_check'
                 AND pg_get_constraintdef(oid) LIKE '%''replay_failed_batch''%') THEN
    ALTER TABLE agent_result_calls
        DROP CONSTRAINT IF EXISTS agent_result_calls_operation_check,
        ADD CONSTRAINT agent_result_calls_operation_check CHECK
          (operation IN ('wait_for_results','cancel_batch','replay_work','replay_failed_batch')) NOT VALID;
  END IF;
END $operations$;

CREATE TABLE IF NOT EXISTS agent_work_failures (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id uuid NOT NULL REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    replay_generation bigint NOT NULL CHECK (replay_generation>=0),
    attempt integer NOT NULL CHECK (attempt>=0),
    outcome text NOT NULL CHECK (outcome IN ('retry','failed','dead_letter')),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 64),
    failed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS agent_work_failures_message_idx ON agent_work_failures(message_id,id DESC);

-- Return a finite vocabulary. A native worker's error can contain credentials,
-- customer data or instructions. Never copy that string into the agent ledger.
CREATE OR REPLACE FUNCTION agent_work_failure_reason(detail text, code text, job_state text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
 SELECT CASE
    WHEN code='queue_lease_attempts_exhausted' OR detail ~* 'lease.*(expir|laps)' THEN 'lease_expired'
    WHEN detail ~* 'rate.limit|too many requests|\m429\M' THEN 'rate_limited'
    WHEN detail ~* 'timed? ?out|deadline' THEN 'timeout'
    WHEN detail ~* 'permission|unauthori|forbidden|access denied' THEN 'access_denied'
    WHEN detail ~* 'invalid|malformed|expects a JSON' THEN 'invalid_input'
    WHEN detail ~* 'unavailable|connection|upstream|\m50[234]\M' THEN 'upstream_unavailable'
    WHEN job_state='dead_letter' THEN 'attempts_exhausted'
    WHEN job_state='pending' THEN 'retry_requested'
    ELSE 'worker_failure' END
$$;

CREATE OR REPLACE FUNCTION capture_agent_work_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO agent_work_failures(message_id,replay_generation,attempt,outcome,reason)
    SELECT NEW.id,NEW.replay_generation,NEW.attempts,
           CASE WHEN NEW.state='pending' THEN 'retry' ELSE NEW.state END,
           agent_work_failure_reason(left(NEW.last_error,1024),NEW.outcome_code,NEW.state)
    FROM agent_work_items w WHERE w.message_id=NEW.id AND w.finished_at IS NULL
    FOR KEY SHARE OF w;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER capture_agent_work_failure AFTER UPDATE OF state ON invocations
    FOR EACH ROW WHEN (OLD.source='queue' AND OLD.queue_binding_id IS NOT NULL
      AND OLD.state IN ('dispatching','pending') AND NEW.state IS DISTINCT FROM OLD.state
      AND NEW.state IN ('pending','failed','dead_letter'))
    EXECUTE FUNCTION capture_agent_work_failure();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS capture_agent_work_failure ON invocations;
DROP FUNCTION IF EXISTS capture_agent_work_failure();
DROP FUNCTION IF EXISTS agent_work_failure_reason(text,text,text);
DROP TABLE IF EXISTS agent_work_failures;
-- Retain any newer replay receipts until their normal sweep.
ALTER TABLE agent_result_calls
    DROP CONSTRAINT agent_result_calls_operation_check,
    ADD CONSTRAINT agent_result_calls_operation_check CHECK
      (operation IN ('wait_for_results','cancel_batch')) NOT VALID;
