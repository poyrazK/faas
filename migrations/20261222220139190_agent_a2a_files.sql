-- filename: 20261222220139190_agent_a2a_files.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5b-2: file parts of an inbound A2A task. Each
-- is an agent_artifacts row in the receiving account bound to its task
-- (copy_handoff_id, no copy_of; the 20261222220139150 check allows it).
-- The thread that accepted the task reads it; it is never owned, not
-- counted in the account's file quota (it has no save action), and swept
-- once the task record is gone.
-- Slice 5c-2: the same rows hold the file parts an outside agent returned
-- on an outbound task; the sending thread reads them once it completed.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE VIEW agent_artifact_readers AS
 SELECT f.id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account, f.issuer_revision,
        f.expires_at, (f.copy_of IS NULL)::boolean AS owned
 FROM agent_artifacts f
 WHERE f.copy_of IS NOT NULL OR f.copy_handoff_id IS NULL
 UNION ALL
 SELECT f.id, g.endpoint_id, g.thread_id, g.issuer_org, g.issuer_account, g.issuer_revision,
        g.expires_at, false AS owned
 FROM agent_artifact_grants g JOIN agent_artifacts f ON f.id=g.artifact_id
 JOIN agent_handoffs h ON h.id=g.handoff_id AND h.account_id=f.account_id AND h.org_id IS NOT DISTINCT FROM f.org_id
 JOIN agent_lock_routes r ON r.endpoint_id=g.endpoint_id AND r.account_id=f.account_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id AND r.app_id IN (h.sender_app_id,h.recipient_app_id)
 WHERE h.state IN ('accepted','completed') AND g.expires_at>now() AND h.expires_at>now()
 -- An A2A task's input files are read by the thread that accepted it.
 UNION ALL
 SELECT f.id, h.recipient_endpoint, 'handoff-' || h.id::text, h.recipient_org, h.recipient_account, h.recipient_revision,
        least(f.expires_at, h.expires_at), false AS owned
 FROM agent_artifacts f JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.account_id=f.account_id
 WHERE f.copy_of IS NULL AND h.a2a_consumer_id IS NOT NULL AND h.state='accepted' AND h.expires_at>now()
 -- An outbound task's returned files are read by the thread that sent it.
 UNION ALL
 SELECT f.id, h.sender_endpoint, h.sender_thread, h.sender_org, h.sender_account, h.sender_revision,
        f.expires_at, false AS owned
 FROM agent_artifacts f JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.account_id=f.account_id
 WHERE f.copy_of IS NULL AND h.a2a_remote_id IS NOT NULL AND h.state='completed';
CREATE OR REPLACE VIEW agent_ready_artifacts AS
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        coalesce(x.receipt,a.output) AS receipt, r.app_slug
 FROM agent_artifacts f
 LEFT JOIN agent_postgres_exports x ON x.artifact_id=f.id
 LEFT JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
   AND a.kind='artifact_save' AND a.state='done' AND a.exit_code=0
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE (x.receipt IS NOT NULL OR a.id IS NOT NULL) AND f.deleted_at IS NULL AND f.expires_at>now()
 UNION ALL
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        f.copy_receipt AS receipt, r.app_slug
 FROM agent_artifacts f
 JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.state IN ('accepted','completed') AND h.expires_at>now()
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE f.copy_of IS NOT NULL AND f.copied_at IS NOT NULL AND f.deleted_at IS NULL AND f.expires_at>now()
 UNION ALL
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        f.copy_receipt AS receipt, a.slug AS app_slug
 FROM agent_artifacts f
 JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.account_id=f.account_id
   AND (h.a2a_consumer_id IS NOT NULL OR h.a2a_remote_id IS NOT NULL)
 JOIN apps a ON a.id=f.app_id
 WHERE f.copy_of IS NULL AND f.copied_at IS NOT NULL AND f.deleted_at IS NULL AND f.expires_at>now();
-- +goose StatementEnd
-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE VIEW agent_artifact_readers AS
 SELECT f.id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account, f.issuer_revision,
        f.expires_at, (f.copy_of IS NULL)::boolean AS owned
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
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        coalesce(x.receipt,a.output) AS receipt, r.app_slug
 FROM agent_artifacts f
 LEFT JOIN agent_postgres_exports x ON x.artifact_id=f.id
 LEFT JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
   AND a.kind='artifact_save' AND a.state='done' AND a.exit_code=0
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE (x.receipt IS NOT NULL OR a.id IS NOT NULL) AND f.deleted_at IS NULL AND f.expires_at>now()
 UNION ALL
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        f.copy_receipt AS receipt, r.app_slug
 FROM agent_artifacts f
 JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.state IN ('accepted','completed') AND h.expires_at>now()
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE f.copy_of IS NOT NULL AND f.copied_at IS NOT NULL AND f.deleted_at IS NULL AND f.expires_at>now();
-- +goose StatementEnd
DELETE FROM agent_artifacts WHERE copy_of IS NULL AND copy_handoff_id IS NOT NULL;
