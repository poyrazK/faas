-- filename: 20261215173752060_agent_resource_locks.sql
-- migration-compat: expand
-- ADR-20261214124000. Advisory leases for hosted agent threads.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_resource_locks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket bigint GENERATED ALWAYS AS IDENTITY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    resource text NOT NULL CHECK (resource ~ '^[a-z0-9][a-z0-9._:/-]{0,127}$'),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    app_slug text NOT NULL,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 3600),
    state text NOT NULL CHECK (state IN ('waiting','held','released','expired','cancelled','timed_out','revoked')),
    created_at timestamptz NOT NULL,
    wait_until timestamptz NOT NULL,
    granted_at timestamptz,
    expires_at timestamptz,
    closed_at timestamptz,
    registered boolean NOT NULL DEFAULT false,
    next_attempt_at timestamptz,
    UNIQUE (endpoint_id,thread_id,tool_call_id),
    CHECK (wait_until BETWEEN created_at AND created_at + interval '24 hours'),
    CHECK ((state IN ('waiting','held')) = (closed_at IS NULL)),
    CHECK ((granted_at IS NULL) = (expires_at IS NULL)),
    CHECK (state <> 'held' OR granted_at IS NOT NULL),
    CHECK (state <> 'waiting' OR granted_at IS NULL),
    CHECK (expires_at > granted_at AND expires_at <= granted_at + interval '24 hours')
);

CREATE TABLE IF NOT EXISTS agent_lock_calls (
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL,
    tool_call_id text NOT NULL,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    issued_at timestamptz NOT NULL,
    request_hash bytea NOT NULL,
    result bytea NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (endpoint_id,thread_id,tool_call_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS agent_resource_lock_holder ON agent_resource_locks (account_id,org_id,resource) NULLS NOT DISTINCT WHERE state='held';
CREATE INDEX IF NOT EXISTS agent_resource_lock_queue ON agent_resource_locks (account_id,org_id,resource,ticket) WHERE state='waiting';
CREATE INDEX IF NOT EXISTS agent_resource_lock_expiry ON agent_resource_locks (expires_at) WHERE state='held';
CREATE INDEX IF NOT EXISTS agent_resource_lock_timeout ON agent_resource_locks (wait_until) WHERE state='waiting';
CREATE INDEX IF NOT EXISTS agent_resource_lock_delivery ON agent_resource_locks (next_attempt_at) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_resource_lock_gc ON agent_resource_locks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_lock_calls_account ON agent_lock_calls (account_id,created_at);
CREATE INDEX IF NOT EXISTS agent_lock_calls_gc ON agent_lock_calls (created_at);

CREATE OR REPLACE VIEW agent_lock_routes AS
 SELECT e.id AS endpoint_id,e.account_id,e.app_id,a.org_id,a.slug AS app_slug
 FROM managed_realtime_endpoints e JOIN apps a ON a.id=e.app_id AND a.account_id=e.account_id
 WHERE e.enabled AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=a.id);

CREATE OR REPLACE VIEW agent_live_locks AS
 SELECT l.id FROM agent_resource_locks l JOIN agent_lock_routes r
 ON r.endpoint_id=l.endpoint_id AND r.account_id=l.account_id AND r.app_id=l.app_id AND r.app_slug=l.app_slug
 AND r.org_id IS NOT DISTINCT FROM l.org_id
 WHERE NOT EXISTS (SELECT 1 FROM agent_callback_revocations c
   WHERE c.endpoint_id=l.endpoint_id AND c.thread_id=l.thread_id AND c.revoked_at >= l.issued_at);
-- +goose StatementEnd

-- +goose Down
DROP VIEW IF EXISTS agent_live_locks;
DROP VIEW IF EXISTS agent_lock_routes;
DROP TABLE IF EXISTS agent_lock_calls;
DROP TABLE IF EXISTS agent_resource_locks;
