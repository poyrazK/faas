-- name: WriteBuildDependencyGate :exec
INSERT INTO deployment_build_dependency_gates(deployment_id,progress,check_after)
VALUES ($1,$2,$3)
ON CONFLICT (deployment_id) DO UPDATE SET progress=EXCLUDED.progress,check_after=EXCLUDED.check_after;

-- name: ReadBuildDependencyGate :one
SELECT progress FROM deployment_build_dependency_gates WHERE deployment_id=$1 FOR UPDATE;

-- name: ProjectBuildDependencyGate :exec
UPDATE deployments SET stage_state=jsonb_set(stage_state,'{build_dependency_gate}',$2::jsonb,true) WHERE id=$1;

-- name: ReadBuildDependencyClaim :one
SELECT b.started_at FROM builds b
WHERE b.id=$1 AND b.deployment_id=$2 AND b.status='running'
FOR UPDATE;

-- name: DeferBuildDependencyClaim :exec
UPDATE builds SET status='queued', started_at=NULL, was_requeued = true, cache_status=NULL, cache_key_sha256=NULL
 WHERE id=$1 AND status='running';

-- name: ReadBuildDependencyTarget :one
SELECT d.status,d.traffic_percent,coalesce(d.parked_reason,'')::text AS parked_reason,
 NOT EXISTS (SELECT 1 FROM deployments newer WHERE newer.app_id=d.app_id AND newer.scope=d.scope AND newer.revision>d.revision)::boolean AS latest,
 EXISTS (SELECT 1 FROM builds b WHERE b.deployment_id=d.id AND b.status='succeeded')::boolean AS built
FROM deployments d JOIN apps a ON a.id=d.app_id
JOIN deployments candidate ON candidate.id=sqlc.arg(candidate_id)::uuid
JOIN apps owner ON owner.id=candidate.app_id
WHERE d.id=sqlc.arg(dependency_id)::uuid AND a.id=sqlc.arg(dependency_app_id)::uuid
 AND a.account_id=owner.account_id AND a.project_id=owner.project_id AND owner.project_id IS NOT NULL
 AND a.id<>owner.id AND a.workload_name=sqlc.arg(service)::text AND a.status<>'deleted'
 AND coalesce(a.preview_of_slug,'')='' AND coalesce(owner.preview_of_slug,'')=''
 AND (sqlc.arg(image_pin)::boolean OR (a.workload_class<>'job' AND coalesce(a.manifest->>'execution_mode','')<>'job'))
 AND d.scope=candidate.scope AND (sqlc.arg(image_pin)::boolean OR d.environment_workload_runtime IS NULL)
FOR SHARE OF d;

-- name: LatestBuiltDeploymentForScope :one
-- The newest build-only deployment of an app in a scope
-- (ADR-20261209221722 amendment 2).
SELECT d.id::text FROM deployments d
WHERE d.app_id=sqlc.arg(app_id)::uuid AND d.scope=sqlc.arg(scope)::text
 AND d.status='built' AND d.deleted_at IS NULL
ORDER BY d.created_at DESC, d.id DESC LIMIT 1;

-- name: ListReplacedBuiltDeployments :many
-- Build-only deployments a newer deployment of their app and scope replaced
-- before replaced_before, that no unfinished build still reads.
SELECT d.id::text AS deployment_id, a.slug::text AS app_slug, coalesce(d.rootfs_key,'')::text AS rootfs_key
FROM deployments d JOIN apps a ON a.id=d.app_id
WHERE d.status='built' AND d.deleted_at IS NULL AND a.status<>'deleted'
 AND EXISTS (SELECT 1 FROM deployments n WHERE n.app_id=d.app_id AND n.scope=d.scope
   AND n.deleted_at IS NULL AND n.status IN ('built','live','superseded')
   AND n.created_at<sqlc.arg(replaced_before)::timestamptz
   AND (n.created_at>d.created_at OR (n.created_at=d.created_at AND n.id>d.id)))
 AND NOT EXISTS (SELECT 1 FROM deployment_build_dependency_gates g JOIN deployments r ON r.id=g.deployment_id
   WHERE r.status IN ('pending','building') AND r.deleted_at IS NULL
     AND g.progress->'dependencies' @> jsonb_build_array(jsonb_build_object('deployment_id', d.id::text)))
ORDER BY d.created_at, d.id LIMIT sqlc.arg(batch_limit)::int;

-- name: RetireBuiltDeployment :execrows
UPDATE deployments SET deleted_at=now(), deleted_by_principal='system'
WHERE id=sqlc.arg(deployment_id)::uuid AND status='built' AND deleted_at IS NULL;

-- name: RecordBuildDeploymentArtifact :exec
-- A build-only deployment ends here as built (ADR-20261209221722 amendment
-- 2): nothing lists it for imaging and it never takes traffic.
UPDATE deployments SET rootfs_path=sqlc.arg(rootfs_path)::text, rootfs_key=sqlc.arg(rootfs_key)::text,
 rootfs_bytes=sqlc.arg(rootfs_bytes)::bigint,
 status=CASE WHEN sqlc.arg(build_only)::boolean THEN 'built' ELSE status END,
 traffic_percent=CASE WHEN sqlc.arg(build_only)::boolean THEN 0 ELSE traffic_percent END
WHERE id=sqlc.arg(deployment_id)::uuid;

-- name: BuildImagePinned :one
-- Whether a pending or building deployment's build gate pins the deployment's
-- kept image.
SELECT EXISTS (SELECT 1 FROM deployment_build_dependency_gates g JOIN deployments r ON r.id=g.deployment_id
 WHERE r.status IN ('pending','building') AND r.deleted_at IS NULL
   AND g.progress->'dependencies' @> jsonb_build_array(jsonb_build_object('deployment_id', sqlc.arg(deployment_id)::text)))::boolean AS pinned;
