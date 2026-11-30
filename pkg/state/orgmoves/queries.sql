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
-- The live managed PostgreSQL databases bound to these apps, which move with
-- them.
SELECT d.id, d.name, d.service_class
FROM managed_postgres_databases d
WHERE d.id = ANY (org_resource_move_databases(sqlc.arg(app_ids)::uuid[]))
ORDER BY d.name, d.id;

-- name: LiveDatabases :one
-- The databases an organization's plan counts: every one not being deleted.
SELECT count(*) FROM managed_postgres_databases
WHERE org_id = sqlc.arg(org_id)::uuid AND state NOT IN ('deleting', 'deleted');
