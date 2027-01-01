-- name: ListOldTabReleases :many
-- Releases a browser tab opened before a deploy may still load from
-- (ADR-20261225160000): serving ones, and replaced ones inside their pin
-- window. A release that was aborted or rolled back is never one of them. A
-- rollback goes to an older release: going to a newer one undoes a rollback.
SELECT d.id
FROM deployments d
JOIN apps a ON a.id = d.app_id AND a.status <> 'deleted'
WHERE d.app_id = sqlc.arg(app_id)::uuid AND d.scope = sqlc.arg(scope)::text AND d.status = 'live'
  AND (d.traffic_percent > 0 OR (
    EXISTS (SELECT 1 FROM deployment_revision_pins p WHERE p.deployment_id = d.id AND p.expires_at > now())
    AND d.rollout_state <> 'aborted'
    AND NOT EXISTS (SELECT 1 FROM deployment_rollbacks r JOIN deployments t ON t.id = r.target_deployment_id
      WHERE r.app_id = d.app_id AND r.from_deployment_id = d.id AND r.status <> 'failed' AND t.created_at < d.created_at)
    AND NOT EXISTS (SELECT 1 FROM deployment_rollback_operations o JOIN deployments t ON t.id = o.target_deployment_id
      WHERE o.app_id = d.app_id AND o.current_deployment_id = d.id AND o.status = 'complete' AND t.created_at < d.created_at)
    AND NOT EXISTS (SELECT 1 FROM deployments t JOIN project_release_activation_receipts p ON p.deployment_id = t.id
      JOIN project_release_sets s ON s.id = p.release_id AND s.rollback_source_release_id IS NOT NULL
      WHERE t.app_id = d.app_id AND t.created_at < d.created_at AND p.previous_deployment_id = d.id)))
ORDER BY d.created_at DESC, d.id DESC
LIMIT sqlc.arg(row_limit)::integer;
