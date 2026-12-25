-- name: ListOldTabReleases :many
-- Releases a browser tab opened before a deploy may still load from
-- (ADR-20261225160000): serving ones, and replaced ones inside their pin
-- window. A release that was aborted or rolled back is never one of them.
SELECT d.id
FROM deployments d
JOIN apps a ON a.id = d.app_id AND a.status <> 'deleted'
WHERE d.app_id = sqlc.arg(app_id)::uuid AND d.scope = sqlc.arg(scope)::text AND d.status = 'live'
  AND (d.traffic_percent > 0 OR (
    EXISTS (SELECT 1 FROM deployment_revision_pins p WHERE p.deployment_id = d.id AND p.expires_at > now())
    AND d.rollout_state <> 'aborted'
    AND NOT EXISTS (SELECT 1 FROM deployment_rollbacks r
      WHERE r.app_id = d.app_id AND r.from_deployment_id = d.id AND r.status <> 'failed')))
ORDER BY d.created_at DESC, d.id DESC
LIMIT sqlc.arg(row_limit)::integer;
