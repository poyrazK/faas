-- ADR-20261019120004 amendment 2: the Compose datastore services a project's
-- last non-atomic deploy declared.

-- name: UpsertProjectComposeDatastores :execrows
INSERT INTO project_compose_datastores (project_id, account_id, names, updated_at)
SELECT p.id, p.account_id, sqlc.arg(names)::text[], now()
FROM projects p
WHERE p.id = sqlc.arg(project_id)::uuid AND p.account_id = sqlc.arg(account_id)::uuid
ON CONFLICT (project_id) DO UPDATE SET names = EXCLUDED.names, updated_at = now();

-- name: GetProjectComposeDatastores :many
SELECT names FROM project_compose_datastores
WHERE project_id = sqlc.arg(project_id)::uuid AND account_id = sqlc.arg(account_id)::uuid;
