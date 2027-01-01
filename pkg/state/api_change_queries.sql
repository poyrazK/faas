-- name: InsertDeploymentAPIChanges :exec
-- A replayed deploy keeps its first check: the second would compare the
-- release with itself. Releases with the same document share one copy.
WITH d AS (
    SELECT app_id FROM deployments WHERE id = sqlc.arg(deployment_id)
), doc AS (
    INSERT INTO app_api_documents (app_id, sha256, body)
    SELECT d.app_id, sqlc.narg(document_sha256)::bytea, sqlc.narg(document_body)::bytea
    FROM d WHERE sqlc.narg(document_sha256)::bytea IS NOT NULL
    ON CONFLICT (app_id, sha256) DO NOTHING
)
INSERT INTO deployment_api_changes (deployment_id, app_id, baseline_id, status, policy, accepted, document_sha256, document_path, findings)
SELECT sqlc.arg(deployment_id), d.app_id, sqlc.narg(baseline_id), sqlc.arg(status), sqlc.arg(policy), sqlc.arg(accepted),
       sqlc.narg(document_sha256)::bytea, sqlc.arg(document_path), sqlc.arg(findings)
FROM d
ON CONFLICT (deployment_id) DO NOTHING;

-- name: GetDeploymentAPIChanges :one
SELECT * FROM deployment_api_changes WHERE deployment_id = sqlc.arg(deployment_id);

-- name: GetDeploymentAPIDocument :one
SELECT doc.body FROM deployment_api_changes c
JOIN app_api_documents doc ON doc.app_id = c.app_id AND doc.sha256 = c.document_sha256
WHERE c.deployment_id = sqlc.arg(deployment_id);

-- name: CopyDeploymentAPIChanges :exec
-- A retry deploys the original's source again.
INSERT INTO deployment_api_changes (deployment_id, app_id, baseline_id, status, policy, accepted, document_sha256, document_path, findings)
SELECT sqlc.arg(deployment_id), c.app_id, c.baseline_id, c.status, c.policy, c.accepted, c.document_sha256, c.document_path, c.findings
FROM deployment_api_changes c WHERE c.deployment_id = sqlc.arg(original_id)
ON CONFLICT (deployment_id) DO NOTHING;

-- name: ListAPIRouteCalls :many
-- Who called each route of an environment, from retained request telemetry.
-- The identity joins check ownership: an ID of another account has no name.
WITH calls AS (
    SELECT rt.route, c.id AS consumer_id, t.id AS platform_tenant_id, COALESCE(c.name, t.name, '') AS name,
           SUM(rt.count::bigint)::bigint AS requests, MAX(rt.received_at)::timestamptz AS last_called_at
    FROM request_telemetry rt
    JOIN deployments d ON d.id = rt.deployment_id AND d.app_id = rt.app_id AND d.scope = sqlc.arg(scope)
    LEFT JOIN api_consumers c ON c.id = rt.consumer_id AND c.account_id = rt.account_id AND c.app_id = rt.app_id
    LEFT JOIN platform_tenants t ON t.id = rt.platform_tenant_id AND t.account_id = rt.account_id
    WHERE rt.app_id = sqlc.arg(app_id) AND rt.received_at >= sqlc.arg(since_at) AND NOT rt.platform_refusal
    GROUP BY rt.route, c.id, t.id, c.name, t.name
)
SELECT route, COALESCE(consumer_id::text, '')::text AS consumer_id, COALESCE(platform_tenant_id::text, '')::text AS platform_tenant_id,
       name::text AS name, requests, last_called_at
FROM calls ORDER BY requests DESC, route, consumer_id, platform_tenant_id
LIMIT sqlc.arg(row_limit);
