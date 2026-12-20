-- filename: 20261217193007829_agent_hosted_queue_eligibility.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up

-- Match json.Marshal(json.RawMessage(payload)) for PostgreSQL jsonb output.
-- Keep the 1024-byte limit in sync with api.AgentQueuePayloadBytes. Changing
-- this predicate requires rebuilding both partial indexes with a new version.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION agent_queue_payload_fits(payload jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE AS $$
DECLARE
    body text COLLATE "C" := payload::text;
BEGIN
    -- jsonb adds at most one separator space per compact byte. Most jobs
    -- fit even with those spaces and need no escaping or second pass.
    IF octet_length(body) > 2048 THEN
        RETURN false;
    END IF;
    IF body ~ U&'[<>&\2028\2029]' THEN
        -- Each of these characters takes six ASCII bytes on the wire.
        body := regexp_replace(body, U&'[<>&\2028\2029]', 'xxxxxx', 'g');
    END IF;
    IF octet_length(body) <= 1024 THEN
        RETURN true;
    END IF;
    -- Preserve complete quoted strings (including escaped quotes). Only
    -- spaces outside them are jsonb formatting, not part of the payload.
    RETURN octet_length(regexp_replace(body, $re$("([^"\\]|\\.)*")| $re$, $keep$\1$keep$, 'g')) <= 1024;
END $$;
-- +goose StatementEnd

-- The two address forms use different ordered indexes, just like native
-- pull leases. No per-claim walk past a backlog of native-only messages.
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$
BEGIN
    -- A cancelled concurrent build can leave an invalid index behind.
    IF EXISTS (SELECT 1 FROM pg_index WHERE indrelid='invocations'::regclass
        AND indexrelid=to_regclass('invocations_agent_queue_binding_idx') AND NOT indisvalid) THEN
        DROP INDEX invocations_agent_queue_binding_idx;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indrelid='invocations'::regclass
        AND indexrelid=to_regclass('invocations_agent_queue_name_idx') AND NOT indisvalid) THEN
        DROP INDEX invocations_agent_queue_name_idx;
    END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS invocations_agent_queue_binding_idx
    ON invocations (app_id, queue_binding_id, due_at, created_at, id)
    WHERE source='queue' AND state='pending' AND queue_binding_id IS NOT NULL
      AND agent_queue_payload_fits(payload);
CREATE INDEX CONCURRENTLY IF NOT EXISTS invocations_agent_queue_name_idx
    ON invocations (app_id, queue_name, due_at, created_at, id)
    WHERE source='queue' AND state='pending' AND queue_binding_id IS NULL
      AND agent_queue_payload_fits(payload);
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS invocations_agent_queue_name_idx;
DROP INDEX CONCURRENTLY IF EXISTS invocations_agent_queue_binding_idx;
DROP FUNCTION IF EXISTS agent_queue_payload_fits(jsonb);
RESET lock_timeout;
