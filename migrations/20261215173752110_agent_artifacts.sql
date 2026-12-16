-- filename: 20261215173752110_agent_artifacts.sql
-- migration-compat: expand
-- ADR-20261214153100. The object key derives from the save action UUID.
-- Retain the cleanup record even when the source endpoint is deleted.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_artifacts (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    org_id uuid,
    app_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 128),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    deleted_at timestamptz,
    sweep_after timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_artifact_owner_idx ON agent_artifacts(account_id,endpoint_id,thread_id,created_at DESC);
CREATE INDEX IF NOT EXISTS agent_artifact_sweep_idx ON agent_artifacts(sweep_after);
CREATE TABLE IF NOT EXISTS agent_artifact_grants (
    artifact_id uuid NOT NULL REFERENCES agent_artifacts(id) ON DELETE CASCADE,
    handoff_id uuid NOT NULL REFERENCES agent_handoffs(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    tool_call_id text NOT NULL,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 86400),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (artifact_id,handoff_id)
);
CREATE INDEX IF NOT EXISTS agent_artifact_grant_reader_idx ON agent_artifact_grants(endpoint_id,thread_id,expires_at);
CREATE INDEX IF NOT EXISTS agent_artifact_grant_handoff_idx ON agent_artifact_grants(handoff_id);

-- Pin both app identities and their organization. A new callback on the
-- same thread can read saved work after the previous callback is retired.
CREATE OR REPLACE VIEW agent_artifact_readers AS
 SELECT f.id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account, f.issuer_revision,
        f.expires_at, true AS owned
 FROM agent_artifacts f
 UNION ALL
 SELECT f.id, g.endpoint_id, g.thread_id, g.issuer_org, g.issuer_account, g.issuer_revision,
        g.expires_at, false AS owned
 FROM agent_artifact_grants g JOIN agent_artifacts f ON f.id=g.artifact_id
 JOIN agent_handoffs h ON h.id=g.handoff_id AND h.account_id=f.account_id AND h.org_id IS NOT DISTINCT FROM f.org_id
 JOIN agent_lock_routes r ON r.endpoint_id=g.endpoint_id AND r.account_id=f.account_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id AND r.app_id IN (h.sender_app_id,h.recipient_app_id)
 WHERE h.state IN ('accepted','completed') AND g.expires_at>now() AND h.expires_at>now();

CREATE OR REPLACE VIEW agent_ready_artifacts AS
 SELECT f.*, a.output AS receipt, r.app_slug
 FROM agent_artifacts f
 JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE a.kind='artifact_save' AND a.state='done' AND a.exit_code=0 AND f.deleted_at IS NULL AND f.expires_at>now();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW IF EXISTS agent_ready_artifacts;
DROP VIEW IF EXISTS agent_artifact_readers;
DROP TABLE IF EXISTS agent_artifact_grants;
DROP TABLE IF EXISTS agent_artifacts;
