-- filename: 20261215173752170_agent_work_files.sql
-- migration-compat: expand
-- ADR-20261215071800. File references are scoped to one native message.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_work_files (
    message_id uuid NOT NULL REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    artifact_id uuid NOT NULL REFERENCES agent_artifacts(id) ON DELETE CASCADE,
    direction text NOT NULL CHECK (direction IN ('input','output')),
    position_index integer NOT NULL CHECK (position_index BETWEEN 1 AND 4),
    reader_call_id uuid REFERENCES agent_queue_calls(id) ON DELETE SET NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (message_id,direction,artifact_id),
    UNIQUE (message_id,direction,position_index)
);
CREATE INDEX IF NOT EXISTS agent_work_files_artifact_idx ON agent_work_files(artifact_id);
CREATE INDEX IF NOT EXISTS agent_work_files_reader_idx ON agent_work_files(reader_call_id);

-- A delayed import must use the exact claim or producer call that admitted
-- it. The empty access ID preserves existing owner and handoff reads.
CREATE OR REPLACE VIEW agent_file_access AS
 SELECT a.*, ''::text AS access_id, NULL::uuid AS message_id, ''::text AS direction
 FROM agent_artifact_readers a
 UNION ALL
 SELECT f.id,c.endpoint_id,c.thread_id,g.issuer_org,g.issuer_account,g.issuer_revision,
    least(f.expires_at,p.created_at+interval '48 hours',
          CASE WHEN g.direction='input' THEN i.lease_expires_at END) AS expires_at,
    false AS owned,c.id::text AS access_id,g.message_id,g.direction
 FROM agent_work_files g
 JOIN agent_artifacts f ON f.id=g.artifact_id
 JOIN agent_work_items w ON w.message_id=g.message_id
 JOIN agent_queue_calls p ON p.id=w.producer_id AND p.operation='enqueue'
   AND p.account_id=f.account_id AND p.app_id=f.app_id AND p.org_id IS NOT DISTINCT FROM f.org_id
 JOIN agent_queue_calls c ON c.id=g.reader_call_id AND c.account_id=p.account_id AND c.app_id=p.app_id
   AND c.org_id IS NOT DISTINCT FROM p.org_id AND c.binding_id=p.binding_id
 JOIN agent_lock_routes r ON r.endpoint_id=c.endpoint_id AND r.account_id=c.account_id
   AND r.app_id=c.app_id AND r.org_id IS NOT DISTINCT FROM c.org_id
 JOIN queue_bindings b ON b.id=c.binding_id AND b.account_id=c.account_id AND b.app_id=c.app_id
   AND b.enabled AND b.mode='pull' AND b.retired_at IS NULL AND b.deployment_scope=''
 LEFT JOIN invocations i ON g.direction='input' AND i.id=g.message_id AND i.queue_binding_id=c.binding_id
   AND i.account_id=c.account_id AND i.app_id=c.app_id AND i.source='queue'
 LEFT JOIN invocation_queue_lease_receipts l ON l.invocation_id=i.id AND l.attempt=i.attempts
   AND l.replay_generation=i.replay_generation
 WHERE f.deleted_at IS NULL AND f.expires_at>statement_timestamp()
   AND p.created_at+interval '48 hours'>statement_timestamp()
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
      AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at)
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=c.endpoint_id
      AND v.thread_id=c.thread_id AND v.revoked_at>=c.issued_at)
   AND ((g.direction='output' AND c.id=p.id AND w.finished_at IS NOT NULL)
     OR (g.direction='input' AND c.operation='claim_work' AND w.finished_at IS NULL
       AND i.state='dispatching' AND i.lease_expires_at>statement_timestamp()
       AND l.lease_expires_at>statement_timestamp()
       AND c.lease_fingerprint=sha256(convert_to(l.token_hash,'UTF8'))));
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW IF EXISTS agent_file_access;
DROP TABLE IF EXISTS agent_work_files;
