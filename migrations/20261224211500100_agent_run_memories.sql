-- filename: 20261224211500100_agent_run_memories.sql
-- migration-compat: expand

-- +goose Up
-- The new column locks agent_versions briefly; it has no default, so the
-- table is not rewritten.
SET LOCAL lock_timeout = '5s';

-- ADR-20261224201500: a version opts its runs into remembering, and names
-- the model that reads them. Null is off.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS memory jsonb;

CREATE TABLE IF NOT EXISTS agent_run_memories (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    agent_id      uuid NOT NULL,
    tenant_id     uuid,
    body          text NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 500),
    state         text NOT NULL CHECK (state IN ('active', 'pending')),
    source_run_id uuid NOT NULL,
    replaces      uuid REFERENCES agent_run_memories (id) ON DELETE SET NULL,
    decided_by    text CHECK (char_length(decided_by) BETWEEN 1 AND 128),
    created_at    timestamptz NOT NULL DEFAULT clock_timestamp(),
    confirmed_at  timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at    timestamptz NOT NULL,
    search        tsvector GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, body)) STORED,
    CONSTRAINT agent_run_memories_agent_fkey FOREIGN KEY (account_id, agent_id) REFERENCES agents (account_id, id) ON DELETE CASCADE,
    CONSTRAINT agent_run_memories_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants (account_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_run_memories_body_idx ON agent_run_memories (agent_id, tenant_id, body) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS agent_run_memories_recent_idx ON agent_run_memories (agent_id, tenant_id, state, confirmed_at DESC);
CREATE INDEX IF NOT EXISTS agent_run_memories_account_idx ON agent_run_memories (account_id);
CREATE INDEX IF NOT EXISTS agent_run_memories_tenant_idx ON agent_run_memories (tenant_id) WHERE tenant_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_run_memories_replaces_idx ON agent_run_memories (replaces) WHERE replaces IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_run_memories_expires_idx ON agent_run_memories (expires_at);
CREATE INDEX IF NOT EXISTS agent_run_memories_search_idx ON agent_run_memories USING gin (search);
COMMENT ON TABLE agent_run_memories IS
    'ADR-20261224201500: what an agent''s runs remember, per tenant. outboundd inserts; apid decides, edits and deletes. A pending fact reaches no run.';

CREATE TABLE IF NOT EXISTS agent_run_memory_jobs (
    run_id        uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id    uuid NOT NULL,
    attempts      integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_memory_jobs_created_idx ON agent_run_memory_jobs (created_at);
COMMENT ON TABLE agent_run_memory_jobs IS
    'ADR-20261224201500: succeeded runs whose content outboundd has yet to read for facts. Written with the run''s end; deleted once read.';

-- +goose Down
DROP TABLE IF EXISTS agent_run_memory_jobs;
DROP TABLE IF EXISTS agent_run_memories;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS memory;
