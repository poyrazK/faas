-- migration-compat: expand
-- ADR-20261217102300. Keep the public artifact view's columns and types.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_postgres_exports (
    artifact_id uuid PRIMARY KEY REFERENCES agent_artifacts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    request_sha256 bytea NOT NULL CHECK (octet_length(request_sha256)=32),
    receipt bytea CHECK (octet_length(receipt)<=1024),
    UNIQUE (endpoint_id,thread_id,tool_call_id)
);

CREATE OR REPLACE VIEW agent_ready_artifacts AS
 SELECT f.*, coalesce(x.receipt,a.output) AS receipt, r.app_slug
 FROM agent_artifacts f
 LEFT JOIN agent_postgres_exports x ON x.artifact_id=f.id
 LEFT JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
   AND a.kind='artifact_save' AND a.state='done' AND a.exit_code=0
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE (x.receipt IS NOT NULL OR a.id IS NOT NULL) AND f.deleted_at IS NULL AND f.expires_at>now();

-- +goose Down
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE VIEW agent_ready_artifacts AS
 SELECT f.*, a.output AS receipt, r.app_slug
 FROM agent_artifacts f
 JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE a.kind='artifact_save' AND a.state='done' AND a.exit_code=0 AND f.deleted_at IS NULL AND f.expires_at>now();

DROP TABLE agent_postgres_exports;
