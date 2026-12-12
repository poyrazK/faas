-- name: MoveSubject :many
-- The apps a move would take. A project takes every app in it, a standalone
-- app only itself.
SELECT a.id, a.account_id, a.org_id, a.slug, a.ram_mb, a.status, a.preview_of_slug,
       a.preview_pr_number, a.preview_pr_state, a.sandbox_template
FROM apps a
WHERE (sqlc.arg(kind)::text = 'project' AND a.project_id = sqlc.arg(subject_id)::uuid)
   OR (sqlc.arg(kind)::text = 'app' AND a.id = sqlc.arg(subject_id)::uuid AND a.project_id IS NULL)
ORDER BY a.id;

-- name: MoveProject :one
SELECT id, account_id, org_id, slug FROM projects WHERE id = $1;

-- name: MoveBlockers :many
SELECT b.kind::text AS kind, b.name::text AS name
FROM org_resource_move_blockers(sqlc.arg(from_org_id)::uuid, sqlc.arg(to_org_id)::uuid,
     sqlc.narg(project_id)::uuid, sqlc.arg(app_ids)::uuid[]) b
ORDER BY 1, 2;

-- name: ApplyMove :one
SELECT org_resource_move_apply(sqlc.arg(move_id)::uuid, sqlc.arg(kind)::text, sqlc.arg(subject_id)::uuid,
       sqlc.arg(from_org_id)::uuid, sqlc.arg(to_org_id)::uuid, sqlc.arg(actor_account_id)::uuid)::uuid[] AS app_ids;

-- name: ListMoves :many
-- Moves into or out of one organization, newest first.
SELECT id, kind, subject_id, from_org_id, to_org_id, actor_account_id, app_ids, database_ids, created_at
FROM org_resource_moves
WHERE from_org_id = sqlc.arg(org_id)::uuid OR to_org_id = sqlc.arg(org_id)::uuid
ORDER BY created_at DESC, id
LIMIT sqlc.arg(row_limit)::integer;

-- name: MovingDatabases :many
-- The source organization's managed PostgreSQL databases bound to these
-- apps, which move with them.
SELECT d.id, d.account_id, d.name, d.service_class
FROM managed_postgres_databases d
WHERE d.id = ANY (org_resource_move_databases(sqlc.arg(app_ids)::uuid[], sqlc.arg(from_org_id)::uuid))
ORDER BY d.name, d.id;

-- name: MoveRecord :one
-- What a move recorded, read back in its own transaction.
SELECT app_ids, database_ids FROM org_resource_moves WHERE id = $1;

-- name: LockMoveNamespaces :many
-- The moving apps' storage namespaces, locked first, as every cron write and
-- project apply lock a namespace before its organization (LockCronAccountForApp).
SELECT id FROM resource_namespaces WHERE id = ANY (sqlc.arg(ids)::uuid[]) ORDER BY id FOR UPDATE;

-- name: LockMoveOrgs :many
-- The source and target organizations, locked in id order as alert rule
-- admission locks an app's organization (lockQuotaSubjectTx), so two moves
-- in opposite directions queue instead of deadlocking. NO KEY UPDATE leaves
-- the key-share locks app creation's foreign keys take free, so a deploy
-- into either organization is not blocked behind the move. Adopted means
-- the organization is its apps' billing subject; otherwise the namespace is.
SELECT id, (NOT personal_org AND resource_ownership_enabled)::boolean AS adopted, plan,
       personal_org, personal_owner_account_id
FROM orgs WHERE id = ANY (sqlc.arg(ids)::uuid[]) ORDER BY id FOR NO KEY UPDATE;

-- name: LockMoveActorRole :one
-- The actor's live membership of an organization, held until the move
-- commits so a removal or demotion waits for it, or is seen first.
SELECT role FROM org_memberships
WHERE org_id = sqlc.arg(org_id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND removed_at IS NULL
FOR SHARE;

-- name: LockMoveAccount :one
SELECT plan FROM accounts WHERE id = $1 FOR UPDATE;

-- name: MovedAppCrons :many
-- Crons per moving app with any.
SELECT a.account_id, a.slug, count(*)::integer AS crons FROM crons c JOIN apps a ON a.id = c.app_id
WHERE c.app_id = ANY (sqlc.arg(app_ids)::uuid[]) GROUP BY a.account_id, a.slug ORDER BY 3 DESC, 2;

-- name: MovedAppCronSchedules :many
-- Every moving cron's schedule, for the plan's runs-per-hour cap.
SELECT a.account_id, c.schedule FROM crons c JOIN apps a ON a.id = c.app_id
WHERE c.app_id = ANY (sqlc.arg(app_ids)::uuid[]) ORDER BY a.slug, c.schedule;

-- name: MovedAppAlertRules :many
-- Alert rules per moving app with any.
SELECT a.account_id, a.slug, count(*)::integer AS rules FROM alert_rules r JOIN apps a ON a.id = r.app_id
WHERE r.app_id = ANY (sqlc.arg(app_ids)::uuid[]) GROUP BY a.account_id, a.slug ORDER BY 3 DESC, 2;

-- name: SubjectAlertRules :one
-- A billing subject's alert rules: its account-wide rules and the rules of its
-- live apps, as CreateAlertRuleIfUnderQuota counts them.
SELECT count(*)::integer FROM alert_rules r
LEFT JOIN apps a ON a.id = r.app_id
LEFT JOIN orgs o ON o.id = a.org_id
WHERE (r.app_id IS NULL AND r.account_id = sqlc.arg(subject)::uuid)
   OR (a.status <> 'deleted'
       AND (CASE WHEN NOT o.personal_org AND o.resource_ownership_enabled THEN o.id ELSE a.account_id END) = sqlc.arg(subject)::uuid);

-- name: ConvertProjects :many
-- Every project of an organization being converted to a personal account
-- (ADR-20261204061753), with its storage namespace.
SELECT id, account_id, slug FROM projects WHERE org_id = sqlc.arg(org_id)::uuid ORDER BY slug, id;

-- name: ConvertStandaloneApps :many
-- Every live app of the organization outside a project.
SELECT id, account_id, slug FROM apps
WHERE org_id = sqlc.arg(org_id)::uuid AND project_id IS NULL AND status <> 'deleted'
ORDER BY slug, id;

-- name: ConvertForeignNamespaces :many
-- The organization's projects and live apps that live in another account's
-- namespace, which no move can take into the caller's personal account.
SELECT 'project'::text AS kind, p.slug::text AS name FROM projects p
WHERE p.org_id = sqlc.arg(org_id)::uuid AND p.account_id <> sqlc.arg(account_id)::uuid
UNION ALL
SELECT 'app'::text, a.slug::text FROM apps a
WHERE a.org_id = sqlc.arg(org_id)::uuid AND a.status <> 'deleted' AND a.account_id <> sqlc.arg(account_id)::uuid
ORDER BY 1, 2;

-- name: ConvertLeftoverData :many
-- Managed databases and object buckets still in the organization after every
-- move: they are bound to no app, so no move carried them.
SELECT 'database'::text AS kind, d.name::text AS name FROM managed_postgres_databases d
WHERE d.org_id = sqlc.arg(org_id)::uuid AND d.state <> 'deleted'
UNION ALL
SELECT 'bucket'::text, b.name::text FROM object_buckets b
WHERE b.org_id = sqlc.arg(org_id)::uuid AND b.state <> 'deleted'
ORDER BY 1, 2;

-- name: ConvertOtherMembers :one
-- Active members other than the caller, read after the moves locked the
-- organization.
SELECT count(*)::integer FROM org_memberships
WHERE org_id = sqlc.arg(org_id)::uuid AND account_id <> sqlc.arg(account_id)::uuid AND removed_at IS NULL;

-- name: ConvertRevokeKeys :many
-- Revokes the organization's API keys; their creators are mailed.
UPDATE api_keys SET status = 'revoked', revoked_at = coalesce(revoked_at, now())
WHERE org_id = sqlc.arg(org_id)::uuid AND status <> 'revoked'
RETURNING id, account_id, coalesce(label, '')::text AS label;

-- name: ConvertRevokeInvitations :exec
UPDATE org_invitations SET revoked_at = now()
WHERE org_id = sqlc.arg(org_id)::uuid AND consumed_at IS NULL AND revoked_at IS NULL;

-- name: ConvertLockOrg :one
-- The converting organization, locked so a membership insert (whose foreign
-- key takes KEY SHARE on the row) waits for the conversion or is seen by the
-- member count that follows. Taken after the moves' namespace and NO KEY
-- UPDATE locks, so it only strengthens a lock this transaction holds.
SELECT id FROM orgs WHERE id = sqlc.arg(org_id)::uuid FOR UPDATE;
