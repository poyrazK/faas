-- name: UpsertSecretGrant :one
INSERT INTO secret_grants (app_id, node_id, granted_by_node_id, expires_at)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(node_id)::uuid, sqlc.arg(granted_by_node_id)::uuid, sqlc.arg(expires_at)::timestamptz)
ON CONFLICT (app_id, node_id) DO UPDATE
   SET granted_by_node_id = excluded.granted_by_node_id,
       granted_at = now(),
       expires_at = excluded.expires_at
RETURNING expires_at;

-- name: SecretGrantValid :one
SELECT EXISTS (
    SELECT 1 FROM secret_grants
     WHERE app_id = sqlc.arg(app_id)::uuid
       AND node_id = sqlc.arg(node_id)::uuid
       AND expires_at > sqlc.arg(at)::timestamptz
) AS valid;

-- name: DeleteExpiredSecretGrants :execrows
DELETE FROM secret_grants WHERE expires_at <= sqlc.arg(before)::timestamptz;

-- name: InsertSecretOpenAudit :exec
INSERT INTO secret_open_audit (node_id, app_id, via, entries)
VALUES (sqlc.arg(node_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(via)::text, sqlc.arg(entries)::integer);

-- name: CrashCaptureSealedKey :one
-- A live capture's app and sealed key (ADR-20261110210000 slice 3d).
SELECT app_id, sealed_key FROM crash_captures
 WHERE id = sqlc.arg(id)::uuid AND status <> 'expired' AND sealed_key IS NOT NULL;

-- name: SnapshotSealedKey :one
-- A sealed park or warm snapshot's app and key (ADR-20261110210000 slice
-- 3d-3), through its deployment.
SELECT d.app_id, s.sealed_key FROM snapshots s JOIN deployments d ON d.id = s.deployment_id
 WHERE s.sealed_capture_id = sqlc.arg(id)::uuid AND s.sealed_key IS NOT NULL AND NOT s.delete_pending
 ORDER BY s.created_at DESC LIMIT 1;

-- name: AppSecretCiphertext :one
-- The app's own row (ADR-20261110210000 slice 3d-4).
SELECT ciphertext FROM app_secrets
 WHERE app_id = sqlc.arg(app_id)::uuid AND scope = sqlc.arg(scope)::text AND key = sqlc.arg(key)::text;

-- name: LogDrainHeaderSealed :one
-- A drain of the named app only (ADR-20261110210000 slice 3f).
SELECT auth_header_sealed FROM app_log_drains
 WHERE id = sqlc.arg(id)::uuid AND app_id = sqlc.arg(app_id)::uuid;

-- name: EdgeHeaderSecretSealed :one
-- A header value of the named app that one of its headers rules still
-- references (ADR-20261110210000 slice 3i).
SELECT s.ciphertext FROM edge_rule_header_secrets s
 WHERE s.id = sqlc.arg(id)::uuid AND s.app_id = sqlc.arg(app_id)::uuid
   AND EXISTS (
     SELECT 1 FROM edge_rules r,
       jsonb_array_elements(CASE WHEN jsonb_typeof(r.action->'headers'->'request_headers') = 'array'
         THEN r.action->'headers'->'request_headers' ELSE '[]'::jsonb END) op
      WHERE r.app_id = s.app_id AND r.kind = 'headers' AND op->>'secret_id' = s.id::text);

-- name: ConsumerCredentialSealed :one
-- An active consumer's value for one field of the named app
-- (ADR-20261206150000 §3), with the account it was sealed for.
SELECT c.account_id::text AS account_id, c.sealed_value FROM consumer_credentials c
  JOIN api_consumers k ON k.id = c.consumer_id
 WHERE c.consumer_id = sqlc.arg(consumer_id)::uuid AND c.name = sqlc.arg(name)::text
   AND c.app_id = sqlc.arg(app_id)::uuid AND k.app_id = c.app_id
   AND k.status = 'active' AND k.revoked_at IS NULL;

-- name: RegistryCredentialSealed :one
-- The app's own credential for one registry host (ADR-20261110210000 slice
-- 3j), else its project's (ADR-20261205140000).
SELECT c.username, c.password_encrypted FROM (
    SELECT 0 AS rank, a.username, a.password_encrypted FROM app_registry_credentials a
     WHERE a.app_id = sqlc.arg(app_id)::uuid AND a.registry = sqlc.arg(registry)::text
    UNION ALL
    SELECT 1 AS rank, p.username, p.password_encrypted FROM project_registry_credentials p
      JOIN apps ap ON ap.project_id = p.project_id
     WHERE ap.id = sqlc.arg(app_id)::uuid AND p.registry = sqlc.arg(registry)::text
) c
ORDER BY c.rank
LIMIT 1;

-- name: ProjectRegistryCredentialSealed :one
-- A project's credential for one registry host, for a deploy's image check
-- before the project's apps exist (ADR-20261205140000).
SELECT username, password_encrypted FROM project_registry_credentials
 WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
   AND registry = sqlc.arg(registry)::text;

-- name: NodePreparesAppImage :one
-- An unfinished image preparation of one of the app's deployments held by
-- the node (ADR-20261110210000 slice 3j-2).
SELECT EXISTS (
    SELECT 1 FROM deployment_image_preparations p
      JOIN deployments d ON d.id = p.deployment_id
     WHERE d.app_id = sqlc.arg(app_id)::uuid
       AND p.node_name = sqlc.arg(node_name)::text
       AND p.phase <> 'handed_off'
       AND p.updated_at > sqlc.arg(since)::timestamptz
) AS preparing;

-- name: NodePreparesAccountImage :one
-- An unfinished image preparation held by the node of a deployment of any
-- app in the app's account: imaged reuses a layer across the account's apps
-- and copies the source build's SBOM (ADR-20261117190000 amendment 2).
SELECT EXISTS (
    SELECT 1 FROM deployment_image_preparations p
      JOIN deployments d ON d.id = p.deployment_id
      JOIN apps a ON a.id = d.app_id
      JOIN apps src ON src.account_id = a.account_id
     WHERE src.id = sqlc.arg(app_id)::uuid
       AND p.node_name = sqlc.arg(node_name)::text
       AND p.phase <> 'handed_off'
       AND p.updated_at > sqlc.arg(since)::timestamptz
) AS preparing;

-- name: JobRegistryCredentialSealed :one
-- The job's own credential for one registry host (slice 3j-2b).
SELECT username, password_encrypted FROM job_registry_credentials
 WHERE job_id = sqlc.arg(job_id)::uuid AND registry = sqlc.arg(registry)::text;

-- name: JobMaterializationLease :one
SELECT coalesce(image_materialization_lease_owner, '')::text AS owner,
       coalesce(image_materialization_lease_until, '-infinity'::timestamptz)::timestamptz AS until
  FROM jobs WHERE id = sqlc.arg(id)::uuid;

-- name: BuildRunner :one
-- The build's app, status, start and claiming node (slice 3j-3), and the
-- registry repositories its deployment may pull (slice 3j-4; not recorded
-- when NULL). The Dockerfile options declare its build secrets: the ones the
-- deployment froze win over the app's, as builderd selects them.
SELECT d.app_id, b.status, coalesce(b.started_at, '-infinity'::timestamptz)::timestamptz AS started_at,
       coalesce(b.builder_node_name, '')::text AS builder_node_name,
       (d.build_registry_scope IS NOT NULL)::boolean AS scope_recorded,
       coalesce(d.build_registry_scope, '{}'::text[])::text[] AS build_registry_scope,
       coalesce(nullif(d.inferred_profile->'dockerfile_build', 'null'::jsonb),
                a.manifest->'dockerfile_build', 'null'::jsonb)::jsonb AS dockerfile_build
  FROM builds b JOIN deployments d ON d.id = b.deployment_id JOIN apps a ON a.id = d.app_id
 WHERE b.id = sqlc.arg(id)::uuid;

-- name: InsertJobSecretOpenAudit :exec
INSERT INTO secret_open_audit (node_id, job_id, via, entries)
VALUES (sqlc.arg(node_id)::uuid, sqlc.arg(job_id)::uuid, sqlc.arg(via)::text, 1);

-- name: TriggerConfig :one
-- A trigger of the named app only (ADR-20261110210000 slice 3g).
SELECT kind, config FROM triggers
 WHERE id = sqlc.arg(id)::uuid AND app_id = sqlc.arg(app_id)::uuid;

-- name: PostgresCutoverVerification :one
SELECT c.account_id, c.app_id, m.environment_key, m.access, d.postgres_major,
       m.provider_identity_id, m.credential_ref, m.ciphertext, m.kid, m.value_hash
FROM managed_postgres_cutovers c
JOIN managed_postgres_cutover_credentials m ON m.cutover_id=c.id
JOIN managed_postgres_databases d ON d.id=c.target_database_id AND d.account_id=c.account_id
WHERE c.id=sqlc.arg(cutover_id)::uuid AND c.account_id=sqlc.arg(account_id)::uuid
  AND m.id=sqlc.arg(credential_id)::uuid AND m.state='sealed'
  AND c.state='verifying' AND c.lease_token=sqlc.arg(lease_token)::text AND c.lease_until>clock_timestamp()
  AND d.state='ready' AND d.backend_id=c.target_backend_id
  AND d.backend_fingerprint=c.target_backend_fingerprint
  AND d.provider_resource_id=c.target_resource_id AND d.desired_generation=c.target_generation;

-- name: RecordPostgresVerification :exec
INSERT INTO secret_verification_audit(account_id,app_id,cutover_id,credential_id)
VALUES(sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(cutover_id)::uuid,sqlc.arg(credential_id)::uuid);

-- name: DeploymentAppID :one
-- The app a deployment belongs to (ADR-20261117190000 slice 2).
SELECT app_id FROM deployments WHERE id = sqlc.arg(id)::uuid;

-- name: NodeRunsApp :one
-- An instance of the app on the node that is not over.
SELECT EXISTS (
    SELECT 1 FROM instances
     WHERE app_id = sqlc.arg(app_id)::uuid AND node_id = sqlc.arg(node_id)::uuid
       AND state NOT IN ('stopped', 'failed', 'evicting_account_deleting')
) AS runs;

-- name: NodeRunsJob :one
-- Task placement grants access to the job. A sandbox grants read placement
-- for its unpinned image job or the exact artifact of a live registry pin.
SELECT (EXISTS (
    SELECT 1 FROM instances
     WHERE job_id = sqlc.arg(job_id)::uuid AND node_id = sqlc.arg(node_id)::uuid
       AND state NOT IN ('stopped', 'failed', 'evicting_account_deleting')
) OR EXISTS (
    SELECT 1 FROM sandbox_sessions
     WHERE sqlc.arg(sandbox_boot_key)::text <> ''
       AND image_job_id = sqlc.arg(job_id)::uuid AND NOT requires_app_read
       AND pinned_registry_rootfs_key IS NULL
       AND (node_id = sqlc.arg(node_id)::text OR placed_node_id = sqlc.arg(node_id)::text)
       AND state IN ('starting', 'ready', 'frozen', 'resuming')
) OR EXISTS (
    SELECT 1 FROM sandbox_sessions
     WHERE pinned_registry_rootfs_key = nullif(sqlc.arg(sandbox_boot_key)::text, '')
       AND requires_app_read
       AND state NOT IN ('closed', 'failed', 'expired')
       AND close_requested_at IS NULL AND lease_expires_at > now()
       AND ((state IN ('ready', 'frozen') AND node_id = sqlc.arg(node_id)::text)
         OR (state IN ('starting', 'resuming') AND placed_node_id = sqlc.arg(node_id)::text))
))::boolean AS runs;

-- name: NodeBuildsSharedImage :one
-- The node reserved the shared image copy and has not published it.
SELECT EXISTS (
    SELECT 1 FROM shared_image_layers
     WHERE id = sqlc.arg(id)::uuid AND builder_node = sqlc.arg(node_name)::text AND ready_at IS NULL
) AS builds;

-- name: NodeRunsSandboxTemplateOf :one
-- Unprotected sessions follow the named template's current builds.
SELECT EXISTS (
    SELECT 1 FROM sandbox_sessions s JOIN sandbox_templates t ON t.id = s.template_id
     WHERE t.app_id = sqlc.arg(app_id)::uuid AND NOT s.requires_app_read
       AND (s.node_id = sqlc.arg(node_id)::text OR s.placed_node_id = sqlc.arg(node_id)::text)
       AND s.state IN ('starting', 'ready', 'frozen', 'resuming')
) AS runs;

-- name: SandboxTemplateBootOwner :one
-- The pin grants only the exact rootfs, including after app and template purge.
SELECT s.account_id::text AS account_id FROM sandbox_sessions s
 WHERE s.pinned_template_rootfs_key = sqlc.arg(storage_key)::text AND s.requires_app_read
   AND s.state NOT IN ('closed', 'failed', 'expired')
   AND s.state IN ('starting', 'ready', 'frozen', 'resuming')
   AND (s.node_id = sqlc.arg(node_id)::text OR s.placed_node_id = sqlc.arg(node_id)::text)
   AND s.close_requested_at IS NULL AND s.lease_expires_at > now()
 LIMIT 1;

-- name: NodeBuildsDeployment :one
-- A running build of the deployment the node claimed, started since since.
SELECT EXISTS (
    SELECT 1 FROM builds
     WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND builder_node_name = sqlc.arg(node_name)::text
       AND status = 'running' AND started_at > sqlc.arg(since)::timestamptz
) AS builds;

-- name: NodeRunsSandboxOf :one
-- A live sandbox session of the account placed on the node, or one paused
-- there within a day: its capture and its volumes' last backups upload after
-- the pause (ADR-20261122132055 §2, §4). Two lookups, for an index each.
SELECT (EXISTS (
    SELECT 1 FROM sandbox_sessions
     WHERE account_id = sqlc.arg(account_id)::uuid
       AND (node_id = sqlc.arg(node_id)::text OR placed_node_id = sqlc.arg(node_id)::text)
       AND state IN ('starting', 'ready', 'frozen')
) OR EXISTS (
    SELECT 1 FROM sandbox_sessions
     WHERE account_id = sqlc.arg(account_id)::uuid AND kind = 'persistent'
       AND (node_id = sqlc.arg(node_id)::text OR placed_node_id = sqlc.arg(node_id)::text)
       AND state IN ('pausing', 'paused', 'resuming')
       AND (state <> 'paused' OR paused_at > now() - interval '24 hours')
))::boolean AS runs;

-- name: NodeWritesSandboxVolumeOf :one
-- The node may be writing files into one of the account's named volumes, for
-- no session (ADR-20261228053000 §3).
SELECT EXISTS (
    SELECT 1 FROM sandbox_volume_uploads
     WHERE account_id = sqlc.arg(account_id)::uuid AND state = 'pending' AND claimed_until > now()
       AND sqlc.arg(node_id)::text = ANY(writer_node_ids)
) AS writes;

-- name: NodeHoldsBrowserProfile :one
-- A live sandbox session on the node holds the account's profile; to save it,
-- as its writer. The owner may be an organization, so the session's own
-- account is not compared (ADR-20261203195815 §1).
SELECT EXISTS (
    SELECT 1 FROM sandbox_browser_profiles p JOIN sandbox_sessions s ON s.browser_profile_id = p.id
     WHERE p.id = sqlc.arg(profile_id)::uuid AND p.account_id = sqlc.arg(account_id)::uuid
       AND (s.node_id = sqlc.arg(node_id)::text OR s.placed_node_id = sqlc.arg(node_id)::text)
       AND s.state IN ('starting', 'ready', 'frozen', 'pausing', 'resuming')
       AND (NOT sqlc.arg(write)::boolean OR s.browser_profile_mode = 'read_write')
) AS holds;

-- name: NodeRunsAgentRunOf :one
-- agentd records the node before the run's VM may boot, so before its drives
-- are read.
SELECT EXISTS (
    SELECT 1 FROM agent_runs
     WHERE account_id = sqlc.arg(account_id)::uuid AND node_id = sqlc.arg(node_id)::text AND state = 'running'
) AS runs;

-- name: NodeRunsAgentImageOf :one
-- The node runs an agent run whose version uses the image the app builds.
SELECT EXISTS (
    SELECT 1 FROM agent_images i
      JOIN agent_runs r ON r.account_id = i.account_id AND r.node_id = sqlc.arg(node_id)::text AND r.state = 'running'
      JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
     WHERE i.app_id = sqlc.arg(app_id)::uuid AND v.harness_image = 'build:sha256:' || i.digest
) AS runs;

-- name: NodeBuildsAgentContextOf :one
SELECT EXISTS (
    SELECT 1 FROM agent_context_versions
     WHERE account_id = sqlc.arg(account_id)::uuid AND status = 'building'
       AND build_owner = sqlc.arg(node_name)::text AND build_lease_until > now()
) AS builds;

-- name: NodeBuildsAgentSetupOf :one
SELECT EXISTS (
    SELECT 1 FROM agent_setups
     WHERE account_id = sqlc.arg(account_id)::uuid AND state = 'building'
       AND lease_owner = sqlc.arg(node_name)::text AND lease_expires_at > now()
) AS builds;

-- name: InsertStorageGrantAudit :exec
INSERT INTO storage_grant_audit (node_id, subject_class, subject_id, app_id, access, objects)
VALUES (sqlc.arg(node_id)::uuid, sqlc.arg(subject_class)::text, sqlc.arg(subject_id)::uuid,
        sqlc.narg(app_id)::uuid, sqlc.arg(access)::text, sqlc.arg(objects)::int);

-- name: VerificationLease :one
-- The node verifying a deployment, the deployment's status and scope, and the
-- app's stored verification contract (ADR-20261122220000 amendment 2), and
-- the probe secret its MCP listing names (ADR-20261127191645).
SELECT l.app_id, l.node_name, l.expires_at, d.status, d.scope,
       c.contract::jsonb AS contract,
       COALESCE(m.probe_secret, '')::text AS probe_secret
  FROM deployment_verification_leases l
  JOIN deployments d ON d.id = l.deployment_id AND d.app_id = l.app_id
  LEFT JOIN app_verification_contracts c ON c.app_id = l.app_id
  LEFT JOIN mcp_listings m ON m.app_id = l.app_id AND m.contract IS NOT NULL
 WHERE l.deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: DeveloperExecScopeProtected :one
-- Whether scope is a protected environment of appID's project
-- (ADR-20261128195037 §3). Apps outside a project have none.
SELECT EXISTS (
    SELECT 1 FROM apps a
      JOIN project_environments pe ON pe.project_id = a.project_id AND pe.slug = sqlc.arg(scope)::text
     WHERE a.id = sqlc.arg(app_id)::uuid AND pe.protected
) AS protected;

-- name: AppSecretKeysInScope :many
-- Every sealed key of the app in one scope, for env exec.
SELECT key FROM app_secrets
 WHERE app_id = sqlc.arg(app_id)::uuid AND scope = sqlc.arg(scope)::text
 ORDER BY key
 LIMIT 512;

-- name: LockDeveloperOpens :exec
-- Serializes one person's env exec opens, so the hourly count and the audit
-- append are atomic.
SELECT pg_advisory_xact_lock(hashtextextended('gregale:secretd:developer-open:'||sqlc.arg(user_id)::uuid::text,0));

-- name: InsertDeveloperOpenAudit :exec
INSERT INTO secret_developer_open_audit (account_id, app_id, scope, user_id, entries)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(scope)::text, sqlc.arg(user_id)::uuid, sqlc.arg(entries)::integer);

-- name: CountDeveloperOpensSince :one
-- A person's env exec opens since a time, for the hourly limit.
SELECT count(*)::integer AS opens FROM secret_developer_open_audit
 WHERE user_id = sqlc.arg(user_id)::uuid AND opened_at >= sqlc.arg(since)::timestamptz;

-- name: SecretGroupValueSealed :one
-- A secret group value of the account's own group (ADR-20261208174206 §4).
SELECT g.id AS group_id, v.ciphertext FROM secret_groups g
  JOIN secret_group_values v ON v.group_id = g.id AND v.account_id = g.account_id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.name = sqlc.arg(name)::text AND v.key = sqlc.arg(key)::text;

-- name: AgentRunEgress :one
-- What a run that agentd holds may reach (ADR-20261226200000 §6). live is
-- whether it serves customers. All of these must hold:
--  * It is not a dev run, a test or a replay.
--  * No workflow of a preview or another environment started it. Fan-out
--    members have no workflow of their own, so the run that fans out is asked.
--  * Its version was released: it rolled out, or a production deployment that
--    serves or served pins it, as a canary does. A version that went back is
--    not released, except by a rollout of its own that did not go back.
SELECT r.account_id, v.egress::jsonb AS egress,
  (r.trigger NOT IN ('dev','test') AND g.state = 'active'
   AND EXISTS (SELECT 1 FROM agent_runs s
      LEFT JOIN workflow_runs w ON w.id = s.workflow_run_id
      LEFT JOIN apps a ON a.id = w.app_id
      LEFT JOIN deployments d ON d.id = w.deployment_id
     WHERE s.id = coalesce((SELECT m.fanout_run_id FROM agent_run_fanout_members m WHERE m.run_id = r.id), r.id)
       AND CASE WHEN s.workflow_run_id IS NULL THEN s.trigger <> 'workflow'
                ELSE a.id IS NOT NULL AND coalesce(a.preview_of_slug, '') = ''
                 AND (w.deployment_id IS NULL OR d.scope IN ('default','production')) END)
   AND (EXISTS (SELECT 1 FROM agent_rollouts o
          WHERE o.agent_id = r.agent_id AND o.state IN ('running','completed','superseded')
            AND agent_version_content(o.agent_id, o.to_version) = agent_version_content(r.agent_id, r.agent_version))
     OR (EXISTS (SELECT 1 FROM deployments p
          WHERE p.app_id = g.app_id AND p.scope IN ('default','production')
            AND (p.status = 'live' OR p.serving_ended_at IS NOT NULL)
            AND (p.agents->>g.name)::integer = r.agent_version)
      AND NOT EXISTS (SELECT 1 FROM agent_rollouts o
          WHERE o.agent_id = r.agent_id AND o.state = 'reverted'
            AND agent_version_content(o.agent_id, o.to_version) = agent_version_content(r.agent_id, r.agent_version)))))::boolean AS live
  FROM agent_runs r
  JOIN agents g ON g.id = r.agent_id
  JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
 WHERE r.id = sqlc.arg(run_id)::uuid AND r.lease_token = sqlc.arg(lease_token)::text AND r.lease_expires_at > now()
   AND r.state IN ('starting','running') AND v.egress IS NOT NULL;

-- name: LinkedSecretGroupValueSealed :one
-- A value of the account's own group, while the group is linked to the app or
-- to an environment of its project.
SELECT g.id AS group_id, v.ciphertext FROM secret_groups g
  JOIN secret_group_values v ON v.group_id = g.id AND v.account_id = g.account_id
  JOIN apps a ON a.id = sqlc.arg(app_id)::uuid AND a.account_id = g.account_id
 WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.name = sqlc.arg(name)::text AND v.key = sqlc.arg(key)::text
   AND EXISTS (SELECT 1 FROM secret_group_links l WHERE l.group_id = g.id AND l.account_id = g.account_id
                AND (l.app_id = a.id OR l.project_id = a.project_id));

-- name: InsertSandboxCredentialSealAudit :exec
INSERT INTO sandbox_credential_seal_audit (account_id, group_id, key, credential_set, created_by)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(group_id)::uuid, sqlc.arg(key)::text, sqlc.arg(credential_set)::uuid, sqlc.arg(created_by)::text);

-- name: PostgresDatabaseTaskLogin :one
-- A database task's sealed login and the lease secretd checks before opening
-- it (ADR-20261204214006 amendment 2). The task's account must still own the
-- database.
SELECT t.account_id, t.status, t.lease_token, t.lease_owner, t.lease_expires_at,
       (t.cancel_requested_at IS NOT NULL)::boolean AS cancel_requested,
       (t.login_disabled_at IS NOT NULL)::boolean AS login_disabled,
       t.credential_ciphertext
  FROM postgres_database_tasks t
  JOIN managed_postgres_databases d ON d.id = t.database_id AND d.account_id = t.account_id
 WHERE t.id = sqlc.arg(id)::uuid;

-- name: InsertPostgresDatabaseTaskLoginOpenAudit :exec
INSERT INTO secret_open_audit (node_id, postgres_database_task_id, via, entries)
VALUES (sqlc.arg(node_id)::uuid, sqlc.arg(task_id)::uuid, 'grant', 1);

-- name: InsertSandboxRegistryCredentialSealAudit :exec
INSERT INTO sandbox_registry_credential_seal_audit (account_id, project_id, registry, credential_set, created_by)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(project_id)::uuid, sqlc.arg(registry)::text, sqlc.arg(credential_set)::uuid, sqlc.arg(created_by)::text);
