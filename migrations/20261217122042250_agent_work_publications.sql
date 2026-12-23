-- filename: 20261217122042250_agent_work_publications.sql
-- migration-compat: expand
-- ADR-20261215140800. Only the successful attempt publishes its staged outputs.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Preserve a later operation set when replaying this expansion.
DO $operations$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='agent_queue_calls'::regclass
                 AND conname='agent_queue_calls_operation_check'
                 AND pg_get_constraintdef(oid) LIKE '%''publish_work_artifact''%') THEN
    ALTER TABLE agent_queue_calls
        DROP CONSTRAINT IF EXISTS agent_queue_calls_operation_check,
        ADD CONSTRAINT agent_queue_calls_operation_check CHECK
          (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work',
                         'checkpoint_work','clear_work_checkpoint','publish_work_artifact')) NOT VALID;
  END IF;
END $operations$;

-- Rebind on each hosted claim. Native leases cannot match a stale fingerprint.
ALTER TABLE agent_work_dependencies
    ADD COLUMN IF NOT EXISTS reader_call_id uuid REFERENCES agent_queue_calls(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS issuer_org text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS issuer_account text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS issuer_revision bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS agent_work_dependencies_reader_idx ON agent_work_dependencies(reader_call_id);

-- Historical IDs survive file deletion. Reads require a live file in
-- agent_ready_artifacts. Both tables expire with the work index.
CREATE TABLE IF NOT EXISTS agent_work_publications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    message_id uuid NOT NULL REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    claim_id uuid NOT NULL,
    artifact_id uuid NOT NULL,
    name text NOT NULL CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$'),
    slot integer NOT NULL CHECK (slot BETWEEN 1 AND 4),
    published_at timestamptz,
    UNIQUE (message_id,name),
    UNIQUE (message_id,slot)
);
CREATE TABLE IF NOT EXISTS agent_work_artifact_uses (
    publication_id uuid NOT NULL REFERENCES agent_work_publications(id) ON DELETE CASCADE,
    consumer_id uuid NOT NULL REFERENCES agent_work_items(message_id) ON DELETE CASCADE,
    imported_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (publication_id,consumer_id)
);
CREATE INDEX IF NOT EXISTS agent_work_artifact_uses_consumer_idx ON agent_work_artifact_uses(consumer_id);

-- Separate from agent_file_access so ordinary imports cannot bypass
-- dependency authorization or the record of successful consumption.
CREATE OR REPLACE VIEW agent_dependency_artifacts AS
 SELECT o.id AS publication_id,o.message_id AS producer_id,o.name,o.artifact_id,
   d.message_id,c.id AS claim_id,c.account_id,c.app_id,c.endpoint_id,c.thread_id,c.queue_name,
   d.issuer_org,d.issuer_account,d.issuer_revision,
   ((array_position(d.prerequisite_ids,o.message_id)-1)*4+o.slot) AS position_index,
   least(f.expires_at,d.expires_at,i.lease_expires_at,l.lease_expires_at,
         p.created_at+interval '48 hours',s.created_at+interval '48 hours') AS expires_at,
   f.receipt,
   'dependency:'||c.id::text||':'||o.id::text||':'||d.message_id::text AS access_id
 FROM agent_work_dependencies d
 JOIN agent_queue_calls c ON c.id=d.reader_call_id AND c.operation='claim_work'
 JOIN agent_work_items w ON w.message_id=d.message_id AND w.finished_at IS NULL
 JOIN agent_queue_calls p ON p.id=w.producer_id AND p.operation='enqueue'
    AND p.account_id=c.account_id AND p.app_id=c.app_id AND p.binding_id=c.binding_id
    AND p.org_id IS NOT DISTINCT FROM c.org_id
 JOIN agent_work_publications o ON o.message_id=ANY(d.prerequisite_ids) AND o.published_at IS NOT NULL
 JOIN agent_work_items up ON up.message_id=o.message_id AND up.finished_at IS NOT NULL
 JOIN agent_queue_calls s ON s.id=up.producer_id AND s.operation='enqueue'
    AND s.account_id=p.account_id AND s.app_id=p.app_id AND s.binding_id=p.binding_id
    AND s.org_id IS NOT DISTINCT FROM p.org_id AND s.endpoint_id=p.endpoint_id AND s.thread_id=p.thread_id
 JOIN agent_ready_artifacts f ON f.id=o.artifact_id AND f.account_id=c.account_id
    AND f.app_id=c.app_id AND f.org_id IS NOT DISTINCT FROM c.org_id
 JOIN agent_lock_routes r ON r.endpoint_id=c.endpoint_id AND r.account_id=c.account_id
    AND r.app_id=c.app_id AND r.org_id IS NOT DISTINCT FROM c.org_id
 JOIN queue_bindings b ON b.id=c.binding_id AND b.account_id=c.account_id AND b.app_id=c.app_id
    AND b.enabled AND b.mode='pull' AND b.retired_at IS NULL AND b.deployment_scope=''
 JOIN invocations i ON i.id=d.message_id AND i.queue_binding_id=c.binding_id
    AND i.account_id=c.account_id AND i.app_id=c.app_id AND i.source='queue' AND i.state='dispatching'
 JOIN invocation_queue_lease_receipts l ON l.invocation_id=i.id AND l.attempt=i.attempts
    AND l.replay_generation=i.replay_generation AND c.lease_fingerprint=sha256(convert_to(l.token_hash,'UTF8'))
 WHERE cardinality(d.remaining_ids)=0 AND d.expires_at>statement_timestamp()
   AND f.expires_at>statement_timestamp() AND i.lease_expires_at>statement_timestamp()
   AND l.lease_expires_at>statement_timestamp()
   AND p.created_at+interval '48 hours'>statement_timestamp() AND s.created_at+interval '48 hours'>statement_timestamp()
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
       AND v.thread_id=p.thread_id AND v.revoked_at>=least(p.issued_at,s.issued_at))
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=c.endpoint_id
       AND v.thread_id=c.thread_id AND v.revoked_at>=c.issued_at);

-- The host writes the access ID. A transfer already running may outlast
-- its lease. Only a successful sandbox write counts as consumption.
CREATE OR REPLACE FUNCTION record_agent_dependency_import() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO agent_work_artifact_uses(publication_id,consumer_id)
    SELECT o.id,d.message_id FROM agent_work_publications o JOIN agent_work_dependencies d
       ON o.message_id=ANY(d.prerequisite_ids)
    WHERE o.id=split_part(NEW.args->>'artifact_access_id',':',3)::uuid
      AND d.message_id=split_part(NEW.args->>'artifact_access_id',':',4)::uuid
      AND o.artifact_id::text=NEW.args->>'key' AND o.published_at IS NOT NULL
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER record_agent_dependency_import AFTER UPDATE OF state ON sandbox_actions
    FOR EACH ROW WHEN (NEW.kind='artifact_import' AND NEW.state='done' AND NEW.exit_code=0
      AND OLD.state='running' AND NEW.args->>'artifact_access_id' LIKE 'dependency:%')
    EXECUTE FUNCTION record_agent_dependency_import();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS record_agent_dependency_import ON sandbox_actions;
DROP FUNCTION IF EXISTS record_agent_dependency_import();
DROP VIEW IF EXISTS agent_dependency_artifacts;
DROP TABLE IF EXISTS agent_work_artifact_uses;
DROP TABLE IF EXISTS agent_work_publications;
ALTER TABLE agent_work_dependencies
    DROP COLUMN reader_call_id, DROP COLUMN issuer_org, DROP COLUMN issuer_account, DROP COLUMN issuer_revision;
ALTER TABLE agent_queue_calls
    DROP CONSTRAINT agent_queue_calls_operation_check,
    ADD CONSTRAINT agent_queue_calls_operation_check CHECK
      (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work',
                     'checkpoint_work','clear_work_checkpoint')) NOT VALID;
