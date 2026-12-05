-- ADR-20261204195146: developer layers handed off before their upload.

-- name: MarkDeploymentLayerPending :exec
INSERT INTO deployment_layer_uploads (deployment_id, node_id, layer_key, state)
VALUES (sqlc.arg(deployment_id), sqlc.arg(node_id), sqlc.arg(layer_key), 'pending')
ON CONFLICT (deployment_id) DO UPDATE
   SET node_id = EXCLUDED.node_id,
       layer_key = EXCLUDED.layer_key,
       state = 'pending',
       created_at = clock_timestamp(),
       updated_at = clock_timestamp();

-- name: ClearDeploymentLayerUpload :exec
DELETE FROM deployment_layer_uploads
 WHERE deployment_id = sqlc.arg(deployment_id)
   AND layer_key = sqlc.arg(layer_key)
   AND state = 'pending';

-- name: MarkDeploymentLayerLost :execrows
UPDATE deployment_layer_uploads
   SET state = 'lost', updated_at = clock_timestamp()
 WHERE deployment_id = sqlc.arg(deployment_id)
   AND layer_key = sqlc.arg(layer_key)
   AND state = 'pending';

-- name: DeploymentLayerUploadByDeployment :one
SELECT deployment_id, node_id, layer_key, state, created_at, updated_at
  FROM deployment_layer_uploads
 WHERE deployment_id = sqlc.arg(deployment_id);

-- name: PendingDeploymentLayerUploadsOnNode :many
SELECT deployment_id, node_id, layer_key, state, created_at, updated_at
  FROM deployment_layer_uploads
 WHERE node_id = sqlc.arg(node_id)
   AND state = 'pending'
 ORDER BY created_at, deployment_id;
