-- ADR-20261225133000: prepared copies of public images shared by accounts.

-- name: FindSharedImageLayer :one
-- A copy with the node's own guest-init wins; an older one still boots, as an
-- account's own cached image does.
SELECT l.id::text AS id, l.storage_key, l.repository, l.image_digest, l.plan, l.format, l.guest_init_digest, l.image_entrypoint, l.image_cmd
  FROM shared_image_layers l
 WHERE l.repository = sqlc.arg(repository)::text AND l.image_digest = sqlc.arg(image_digest)::text
   AND l.plan = sqlc.arg(plan)::text AND l.format = sqlc.arg(format)::integer AND l.ready_at IS NOT NULL
 ORDER BY (l.guest_init_digest = sqlc.arg(guest_init_digest)::text) DESC, l.ready_at DESC
 LIMIT 1;

-- name: ReserveSharedImageLayer :exec
INSERT INTO shared_image_layers (id, storage_key, repository, image_digest, plan, format, guest_init_digest, builder_node)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(storage_key)::text, sqlc.arg(repository)::text, sqlc.arg(image_digest)::text,
  sqlc.arg(plan)::text, sqlc.arg(format)::integer, sqlc.arg(guest_init_digest)::text, sqlc.arg(builder_node)::text);

-- name: PublishSharedImageLayer :execrows
UPDATE shared_image_layers SET ready_at = now(), last_used_at = now(),
  image_entrypoint = sqlc.arg(image_entrypoint)::text[], image_cmd = sqlc.arg(image_cmd)::text[]
 WHERE storage_key = sqlc.arg(storage_key)::text AND ready_at IS NULL;

-- name: DiscardSharedImageReservation :exec
-- The row stays until its artifact's deletion is claimed, so the collector
-- finds what an interrupted cleanup leaves.
UPDATE shared_image_layers SET created_at = 'epoch' WHERE storage_key = sqlc.arg(storage_key)::text AND ready_at IS NULL;

-- name: TouchSharedImageLayer :execrows
UPDATE shared_image_layers SET last_used_at = now()
 WHERE storage_key = sqlc.arg(storage_key)::text AND ready_at IS NOT NULL;

-- name: SharedImageLayerInUse :one
SELECT shared_image_layer_in_use(sqlc.arg(storage_key)::text,
  make_interval(secs => sqlc.arg(idle_seconds)::double precision),
  make_interval(secs => sqlc.arg(build_seconds)::double precision))::boolean AS in_use;

-- name: UnusedSharedImageLayers :many
SELECT storage_key FROM shared_image_layers
 WHERE NOT shared_image_layer_in_use(storage_key,
  make_interval(secs => sqlc.arg(idle_seconds)::double precision),
  make_interval(secs => sqlc.arg(build_seconds)::double precision))
 ORDER BY last_used_at, storage_key
 LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteSharedImageLayer :exec
DELETE FROM shared_image_layers WHERE storage_key = sqlc.arg(storage_key)::text;
