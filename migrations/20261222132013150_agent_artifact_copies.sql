-- filename: 20261222132013150_agent_artifact_copies.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3d: files on a handoff to another account. A
-- share or a completion file is copied into the reading account's storage
-- prefix as a read-only artifact row there, so neither account's storage is
-- read for the other. The copy counts against the sharing account's file
-- quota, is visible only while its handoff is accepted or completed, and
-- the artifact sweep removes it at expiry. A copy's ID derives from its
-- handoff and source file, so one share or completion makes one copy.
-- 20261222132013160 validates the check and builds the quota index.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_artifacts
    ADD COLUMN IF NOT EXISTS copy_of uuid,
    ADD COLUMN IF NOT EXISTS copy_handoff_id uuid,
    ADD COLUMN IF NOT EXISTS copied_by_account uuid,
    ADD COLUMN IF NOT EXISTS copy_receipt bytea,
    ADD COLUMN IF NOT EXISTS copied_at timestamptz;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'agent_artifacts_copy_check' AND conrelid = 'agent_artifacts'::regclass) THEN
    ALTER TABLE agent_artifacts ADD CONSTRAINT agent_artifacts_copy_check CHECK (
      (copy_of IS NULL AND copy_handoff_id IS NULL AND copied_by_account IS NULL AND copy_receipt IS NULL AND copied_at IS NULL)
      -- An A2A task's input file (slice 5b, 20261222132013190): no source,
      -- bound to its task, ready once its receipt is set.
      OR (copy_of IS NULL AND copy_handoff_id IS NOT NULL AND copied_by_account IS NULL AND (copied_at IS NULL) = (copy_receipt IS NULL))
      OR (copy_of IS NOT NULL AND copy_handoff_id IS NOT NULL AND copied_by_account IS NOT NULL
          AND copied_by_account <> account_id AND (copied_at IS NULL) = (copy_receipt IS NULL))) NOT VALID;
  END IF;
END $$;

-- A copy is never owned: its reader cannot share it on or delete it.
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

-- Saved files come with their save action's receipt; a copy carries its own
-- once its bytes are in place. The column list is fixed so the view keeps
-- its shape.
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

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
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
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        coalesce(x.receipt,a.output) AS receipt, r.app_slug
 FROM agent_artifacts f
 LEFT JOIN agent_postgres_exports x ON x.artifact_id=f.id
 LEFT JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
   AND a.kind='artifact_save' AND a.state='done' AND a.exit_code=0
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE (x.receipt IS NOT NULL OR a.id IS NOT NULL) AND f.deleted_at IS NULL AND f.expires_at>now();
-- +goose StatementEnd
DELETE FROM agent_artifacts WHERE copy_of IS NOT NULL;
ALTER TABLE agent_artifacts DROP CONSTRAINT IF EXISTS agent_artifacts_copy_check,
    DROP COLUMN IF EXISTS copied_at, DROP COLUMN IF EXISTS copy_receipt, DROP COLUMN IF EXISTS copied_by_account,
    DROP COLUMN IF EXISTS copy_handoff_id, DROP COLUMN IF EXISTS copy_of;
