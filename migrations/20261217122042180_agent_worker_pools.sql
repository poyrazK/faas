-- filename: 20261217122042180_agent_worker_pools.sql
-- migration-compat: expand
-- ADR-20261215074800. A pool dispatches one native claim per hosted thread.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_worker_pools (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    org_id uuid,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    binding_id uuid NOT NULL REFERENCES queue_bindings(id) ON DELETE CASCADE,
    queue_name text NOT NULL,
    worker_endpoint uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    worker text NOT NULL CHECK (worker LIKE 'worker-%'),
    state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','paused','deleted')),
    max_workers integer NOT NULL CHECK (max_workers BETWEEN 1 AND 32),
    max_jobs integer NOT NULL CHECK (max_jobs BETWEEN 1 AND 10000),
    visibility_seconds integer NOT NULL CHECK (visibility_seconds BETWEEN 1 AND 3600),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    next_check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (endpoint_id<>worker_endpoint)
);
CREATE INDEX IF NOT EXISTS agent_worker_pools_due_idx ON agent_worker_pools(next_check_at,id) WHERE state='active';
CREATE INDEX IF NOT EXISTS agent_worker_pools_account_idx ON agent_worker_pools(account_id,expires_at);
CREATE INDEX IF NOT EXISTS agent_worker_pools_cleanup_idx ON agent_worker_pools(expires_at);

CREATE TABLE IF NOT EXISTS agent_worker_pool_calls (
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    pool_id uuid NOT NULL REFERENCES agent_worker_pools(id) ON DELETE CASCADE,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    receipt bytea NOT NULL CHECK (octet_length(receipt) BETWEEN 1 AND 2048),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (endpoint_id,thread_id,tool_call_id)
);
CREATE INDEX IF NOT EXISTS agent_worker_pool_calls_pool_idx ON agent_worker_pool_calls(pool_id,created_at);

CREATE TABLE IF NOT EXISTS agent_pool_workers (
    claim_id uuid PRIMARY KEY REFERENCES agent_queue_calls(id) ON DELETE CASCADE,
    pool_id uuid NOT NULL REFERENCES agent_worker_pools(id) ON DELETE CASCADE,
    message_id uuid NOT NULL,
    outcome text NOT NULL DEFAULT 'active' CHECK (outcome IN ('active','completed','retried','dead_letter')),
    next_attempt_at timestamptz DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS agent_pool_workers_pool_idx ON agent_pool_workers(pool_id);
CREATE INDEX IF NOT EXISTS agent_pool_workers_due_idx ON agent_pool_workers(next_attempt_at,claim_id) WHERE next_attempt_at IS NOT NULL;

-- A worker profile is an explicitly configured, ordered production inbox.
CREATE OR REPLACE VIEW agent_worker_routes AS
 SELECT r.account_id,r.app_id,r.org_id,r.endpoint_id,e.slug AS worker
 FROM agent_lock_routes r JOIN managed_realtime_endpoints e ON e.id=r.endpoint_id
 WHERE e.slug LIKE 'worker-%' AND EXISTS (
    SELECT 1 FROM managed_realtime_consumer_groups g WHERE g.endpoint_id=e.id
    AND g.channel='agent-inbox' AND g.ordering_metadata_key='thread_id' AND g.paused_at IS NULL AND NOT g.draining);

CREATE OR REPLACE VIEW agent_eligible_pools AS
 SELECT p.id FROM agent_worker_pools p
 JOIN agent_lock_routes r ON r.endpoint_id=p.endpoint_id AND r.account_id=p.account_id AND r.app_id=p.app_id
    AND r.org_id IS NOT DISTINCT FROM p.org_id
 JOIN agent_worker_routes w ON w.endpoint_id=p.worker_endpoint AND w.worker=p.worker
    AND w.app_id=p.app_id AND w.account_id=p.account_id AND w.org_id IS NOT DISTINCT FROM p.org_id
 JOIN queue_bindings b ON b.id=p.binding_id AND b.account_id=p.account_id AND b.app_id=p.app_id
    AND b.queue_name=p.queue_name AND b.enabled AND b.retired_at IS NULL AND b.mode='pull' AND b.deployment_scope=''
 WHERE NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
    AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at);

-- Native cancellation, redelivery and expiry end the old thread's lease
-- without requiring a separate control-plane notification.
CREATE OR REPLACE VIEW agent_pool_attempts AS
 SELECT w.pool_id,w.claim_id,w.message_id,c.thread_id,c.endpoint_id,c.issued_at,
    CASE WHEN w.outcome<>'active' THEN w.outcome
         WHEN i.state='cancelled' THEN 'cancelled'
         WHEN i.state='dispatching' AND i.lease_expires_at>statement_timestamp()
          AND l.lease_expires_at>statement_timestamp() AND c.lease_fingerprint=sha256(convert_to(l.token_hash,'UTF8'))
          THEN 'active' ELSE 'expired' END::text AS status
 FROM agent_pool_workers w JOIN agent_queue_calls c ON c.id=w.claim_id
 LEFT JOIN invocations i ON i.id=w.message_id AND i.app_id=c.app_id AND i.account_id=c.account_id
    AND (i.queue_binding_id=c.binding_id OR (i.queue_binding_id IS NULL AND i.queue_name=c.queue_name))
    AND i.source='queue'
 LEFT JOIN invocation_queue_lease_receipts l ON l.invocation_id=i.id
    AND l.attempt=i.attempts AND l.replay_generation=i.replay_generation;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW IF EXISTS agent_pool_attempts;
DROP VIEW IF EXISTS agent_eligible_pools;
DROP VIEW IF EXISTS agent_worker_routes;
DROP TABLE IF EXISTS agent_pool_workers;
DROP TABLE IF EXISTS agent_worker_pool_calls;
DROP TABLE IF EXISTS agent_worker_pools;
