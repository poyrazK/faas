-- filename: 20261223130113200_agent_versions_spec_digest_idx.sql
-- migration-compat: expand
-- ADR-20261223120000 §2: one version per content of a deployed agent. Deploys
-- of one agent already serialize on the account's agent lock; this is the
-- backstop. A build that was interrupted leaves an invalid index, so it is
-- dropped first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_versions_spec_digest_idx;
CREATE UNIQUE INDEX CONCURRENTLY agent_versions_spec_digest_idx
    ON agent_versions (agent_id, spec_digest) WHERE spec_digest IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_versions_spec_digest_idx;
RESET lock_timeout;
