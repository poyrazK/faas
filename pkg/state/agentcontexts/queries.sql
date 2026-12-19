-- ADR-20261218233807 §1: agent context packages. Every write of one account
-- runs under LockAccount, so package counts, version numbers, stored bytes
-- and pruning cannot race.

-- name: LockAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent_contexts:' || sqlc.arg(account_key)::text, 0));

-- name: CountPackages :one
SELECT count(*)::int FROM agent_context_packages WHERE account_id = @account_id;

-- name: PackageByName :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND name = @name;

-- name: PackageByID :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND id = @id;

-- name: ListPackages :many
SELECT p.*,
       (SELECT count(*) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS version_count,
       (SELECT max(v.version) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS latest_version
FROM agent_context_packages p
WHERE p.account_id = @account_id
ORDER BY p.name;

-- name: InsertPackage :one
INSERT INTO agent_context_packages (account_id, name, description)
VALUES (@account_id, @name, @description)
RETURNING *;

-- name: UpdatePackage :one
UPDATE agent_context_packages
SET description = @description,
    next_version = @next_version,
    live_version = sqlc.narg('live_version'),
    previous_live_version = sqlc.narg('previous_live_version'),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeletePackage :exec
DELETE FROM agent_context_packages WHERE id = @id;

-- name: LatestVersion :one
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id ORDER BY version DESC LIMIT 1;

-- name: GetVersion :one
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id AND version = @version;

-- name: ListVersions :many
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id ORDER BY version DESC;

-- name: InsertVersion :exec
INSERT INTO agent_context_package_versions
  (package_id, version, account_id, digest, manifest, warnings, file_count, total_bytes, total_tokens, note)
VALUES (@package_id, @version, @account_id, @digest, @manifest, @warnings, @file_count, @total_bytes, @total_tokens, @note);

-- name: InsertVersionFiles :exec
-- Set-returning functions in one SELECT list advance together, so the
-- arrays (of equal length) zip into rows.
INSERT INTO agent_context_version_files (package_id, version, account_id, path, sha256, size, tokens, title, description)
SELECT @package_id::uuid, @version::int, @account_id::uuid,
       unnest(@paths::text[]), unnest(@shas::text[]), unnest(@sizes::int[]),
       unnest(@tokens::int[]), unnest(@titles::text[]), unnest(@descriptions::text[]);

-- name: VersionFiles :many
SELECT path, sha256, size, tokens, title, description
FROM agent_context_version_files
WHERE package_id = @package_id AND version = @version
ORDER BY path;

-- name: PrunableVersions :many
-- Versions past the newest @keep that are neither live nor previous live.
SELECT v.version FROM agent_context_package_versions v
JOIN agent_context_packages p ON p.id = v.package_id
WHERE v.package_id = @package_id
  AND v.version IS DISTINCT FROM p.live_version
  AND v.version IS DISTINCT FROM p.previous_live_version
  AND v.version NOT IN (SELECT k.version FROM agent_context_package_versions k
                        WHERE k.package_id = @package_id ORDER BY k.version DESC LIMIT @keep)
ORDER BY v.version;

-- name: VersionShas :many
SELECT DISTINCT sha256 FROM agent_context_version_files WHERE package_id = @package_id AND version = @version;

-- name: PackageShas :many
SELECT DISTINCT sha256 FROM agent_context_version_files WHERE package_id = @package_id;

-- name: DeleteVersion :exec
DELETE FROM agent_context_package_versions WHERE package_id = @package_id AND version = @version;

-- name: ExistingBlobs :many
SELECT sha256 FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = ANY(@shas::text[]);

-- name: InsertBlob :exec
INSERT INTO agent_context_blobs (account_id, sha256, body, size)
VALUES (@account_id, @sha256, @body, octet_length(@body::bytea))
ON CONFLICT (account_id, sha256) DO NOTHING;

-- name: StoredBytes :one
SELECT coalesce(sum(size), 0)::bigint FROM agent_context_blobs WHERE account_id = @account_id;

-- name: DeleteUnreferencedBlobs :exec
DELETE FROM agent_context_blobs b
WHERE b.account_id = @account_id AND b.sha256 = ANY(@shas::text[])
  AND NOT EXISTS (SELECT 1 FROM agent_context_version_files f WHERE f.account_id = b.account_id AND f.sha256 = b.sha256);

-- name: GetBlob :one
SELECT body FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = @sha256;

-- name: GetBlobs :many
SELECT sha256, body FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = ANY(@shas::text[]);

-- name: UpsertResolution :one
INSERT INTO agent_context_resolutions (account_id, digest, root_package_id, root_version, body)
VALUES (@account_id, @digest, @root_package_id, @root_version, @body)
ON CONFLICT (account_id, digest) DO UPDATE SET created_at = now()
RETURNING id, created_at;

-- name: GetResolution :one
SELECT * FROM agent_context_resolutions WHERE account_id = @account_id AND id = @id;

-- Context runs and the inspector (ADR-20261218233807 §4–5).

-- name: DigestKey :one
INSERT INTO agent_context_digest_keys (account_id, key) VALUES (@account_id, @key)
ON CONFLICT (account_id) DO UPDATE SET account_id = EXCLUDED.account_id
RETURNING key;

-- name: RecordTurn :one
WITH run AS (
  INSERT INTO agent_context_runs AS r (account_id, run_key, source, turn_count, input_tokens, cached_input_tokens, output_tokens, cost_millicents)
  VALUES (@account_id, @run_key, @source, 1, @input_tokens, @cached_input_tokens, @output_tokens, @cost_millicents)
  ON CONFLICT (account_id, run_key) DO UPDATE SET
    turn_count = r.turn_count + 1,
    input_tokens = r.input_tokens + EXCLUDED.input_tokens,
    cached_input_tokens = r.cached_input_tokens + EXCLUDED.cached_input_tokens,
    output_tokens = r.output_tokens + EXCLUDED.output_tokens,
    cost_millicents = r.cost_millicents + EXCLUDED.cost_millicents,
    last_at = now()
  RETURNING r.id, r.turn_count
), turn AS (
  INSERT INTO agent_context_turns (run_id, n, integration_id, call_id, model, usage_known, input_tokens,
    cached_input_tokens, output_tokens, cost_millicents, content_kept, segments)
  SELECT run.id, run.turn_count, sqlc.narg(integration_id), @call_id, @model, @usage_known, @input_tokens,
    @cached_input_tokens, @output_tokens, @cost_millicents, @content_kept, @segments
  FROM run WHERE run.turn_count <= @turns_max::int
  RETURNING n
)
SELECT run.turn_count, EXISTS (SELECT 1 FROM turn)::boolean AS stored FROM run;

-- name: TouchRun :one
INSERT INTO agent_context_runs AS r (account_id, run_key, source) VALUES (@account_id, @run_key, @source)
ON CONFLICT (account_id, run_key) DO UPDATE SET last_at = now()
RETURNING r.id, r.resolution_id;

-- name: PinRun :exec
UPDATE agent_context_runs SET resolution_id = @resolution_id WHERE id = @id AND resolution_id IS NULL;

-- name: CountContextChange :exec
UPDATE agent_context_runs SET context_changes = context_changes + 1 WHERE id = @id;

-- name: NextEventSeq :one
UPDATE agent_context_runs SET event_count = event_count + 1, last_at = now()
WHERE id = @id AND event_count < @events_max::int
RETURNING event_count;

-- name: InsertEvent :exec
INSERT INTO agent_context_run_events (run_id, seq, kind, resolution_id, package, version, path)
VALUES (@run_id, @seq, @kind, sqlc.narg(resolution_id), @package, @version, @path);

-- name: ListRuns :many
SELECT r.id, r.run_key, r.source, r.resolution_id, r.turn_count, r.input_tokens, r.cached_input_tokens,
  r.output_tokens, r.cost_millicents, r.context_changes, r.created_at, r.last_at,
  coalesce(res.body->'root'->>'name', '')::text AS root_name,
  coalesce((res.body->'root'->>'version')::int, 0)::int AS root_version,
  coalesce((res.body->>'budget_tokens')::bigint, 0)::bigint AS budget_tokens,
  o.result, o.score, o.note, o.recorded_at
FROM agent_context_runs r
LEFT JOIN agent_context_resolutions res ON res.id = r.resolution_id
LEFT JOIN agent_context_run_outcomes o ON o.run_id = r.id
WHERE r.account_id = @account_id
  AND (NOT @paged::boolean OR (r.last_at, r.id) < (@before_at::timestamptz, @before_id::uuid))
ORDER BY r.last_at DESC, r.id DESC
LIMIT @lim;

-- name: GetRun :one
SELECT r.id, r.run_key, r.source, r.resolution_id, r.turn_count, r.input_tokens, r.cached_input_tokens,
  r.output_tokens, r.cost_millicents, r.context_changes, r.created_at, r.last_at,
  coalesce(res.body->'root'->>'name', '')::text AS root_name,
  coalesce((res.body->'root'->>'version')::int, 0)::int AS root_version,
  coalesce((res.body->>'budget_tokens')::bigint, 0)::bigint AS budget_tokens,
  o.result, o.score, o.note, o.recorded_at
FROM agent_context_runs r
LEFT JOIN agent_context_resolutions res ON res.id = r.resolution_id
LEFT JOIN agent_context_run_outcomes o ON o.run_id = r.id
WHERE r.account_id = @account_id AND r.run_key = @run_key;

-- name: RunTurns :many
SELECT * FROM (
  SELECT * FROM agent_context_turns WHERE run_id = @run_id ORDER BY n DESC LIMIT @lim
) t ORDER BY n;

-- name: RunTurn :many
SELECT * FROM agent_context_turns WHERE run_id = @run_id AND n BETWEEN @from_n AND @to_n ORDER BY n;

-- name: LastTurn :one
SELECT * FROM agent_context_turns WHERE run_id = @run_id ORDER BY n DESC LIMIT 1;

-- name: RunEvents :many
SELECT * FROM (
  SELECT * FROM agent_context_run_events WHERE run_id = @run_id ORDER BY seq DESC LIMIT @lim
) e ORDER BY seq;

-- name: ReadPaths :many
SELECT DISTINCT package, path FROM agent_context_run_events WHERE run_id = @run_id AND kind = 'read';

-- name: UpsertOutcome :one
INSERT INTO agent_context_run_outcomes (run_id, result, score, note) VALUES (@run_id, @result, @score, @note)
ON CONFLICT (run_id) DO UPDATE SET result = EXCLUDED.result, score = EXCLUDED.score, note = EXCLUDED.note, recorded_at = now()
RETURNING recorded_at;

-- name: SweepRuns :execrows
DELETE FROM agent_context_runs WHERE id IN (
  SELECT r.id FROM agent_context_runs r JOIN accounts a ON a.id = r.account_id
  WHERE (a.plan = ANY(@plans::text[])) = @in_plans::boolean AND r.last_at < @cutoff
  ORDER BY r.last_at LIMIT @batch
  FOR UPDATE OF r SKIP LOCKED);

-- name: UpsertBinding :one
-- The binding must exist, be the account's, and be on an AI integration.
INSERT INTO agent_context_bindings (app_id, integration_id, account_id, package, version, inject)
SELECT binding.app_id, binding.integration_id, binding.account_id, sqlc.arg(package)::text, sqlc.arg(version)::int, sqlc.arg(inject)::text
  FROM outbound_app_bindings binding
  JOIN outbound_integrations integration ON integration.id = binding.integration_id
 WHERE binding.account_id = sqlc.arg(account_id) AND binding.app_id = sqlc.arg(app_id)
   AND binding.integration_id = sqlc.arg(integration_id)
   AND integration.account_id = sqlc.arg(account_id) AND integration.ai_provider IS NOT NULL
ON CONFLICT (app_id, integration_id) DO UPDATE
   SET package = EXCLUDED.package, version = EXCLUDED.version, inject = EXCLUDED.inject, updated_at = now()
RETURNING app_id, integration_id, package, version, inject, updated_at;

-- name: DeleteBinding :execrows
DELETE FROM agent_context_bindings
 WHERE account_id = sqlc.arg(account_id) AND app_id = sqlc.arg(app_id) AND integration_id = sqlc.arg(integration_id);

-- name: ListBindings :many
SELECT app.slug, binding.integration_id, integration.name AS integration_name, binding.package, binding.version,
       binding.inject, binding.updated_at
  FROM agent_context_bindings binding
  JOIN apps app ON app.id = binding.app_id
  JOIN outbound_integrations integration ON integration.id = binding.integration_id
 WHERE binding.account_id = sqlc.arg(account_id) AND app.status <> 'deleted'
 ORDER BY app.slug, integration.name;

-- name: DeleteBindingsForPackage :exec
DELETE FROM agent_context_bindings WHERE account_id = sqlc.arg(account_id) AND package = sqlc.arg(package);
