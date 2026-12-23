-- filename: 20261217204747022_agent_legacy_queue_leases.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
-- ADR-20261214193800. A name-only invocation has no immutable binding on
-- the message. Its hosted claim does, for the lifetime of this receipt.
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indrelid='agent_queue_calls'::regclass
        AND indexrelid=to_regclass('agent_queue_calls_lease_idx') AND NOT indisvalid) THEN
        DROP INDEX agent_queue_calls_lease_idx;
    END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_queue_calls_lease_idx
    ON agent_queue_calls (lease_fingerprint) WHERE lease_fingerprint IS NOT NULL;

-- Match the same attempt and token as currentAgentLease. Native receipts
-- have no hosted claim, so callers retain their name-based accounting.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION agent_legacy_lease_binding(message uuid, attempt_no integer, generation bigint)
RETURNS uuid LANGUAGE sql STABLE STRICT AS $$
    SELECT c.binding_id FROM invocation_queue_lease_receipts l
    JOIN agent_queue_calls c ON c.lease_fingerprint=sha256(convert_to(l.token_hash,'UTF8'))
    WHERE l.invocation_id=message AND l.attempt=attempt_no AND l.replay_generation=generation
      AND c.operation='claim_work'
$$;
-- +goose StatementEnd
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP FUNCTION IF EXISTS agent_legacy_lease_binding(uuid,integer,bigint);
DROP INDEX CONCURRENTLY IF EXISTS agent_queue_calls_lease_idx;
RESET lock_timeout;
