-- ADR-20261218233807 §1: agent context packages. Every write of one account
-- runs under LockAccount, so package counts, version numbers, stored bytes
-- and pruning cannot race.

-- name: LockAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent_contexts:' || sqlc.arg(account_key)::text, 0));

-- name: CountPackages :one
-- Scratch packages of pull request checks (check_of) are not the customer's.
SELECT count(*)::int FROM agent_context_packages WHERE account_id = @account_id AND check_of IS NULL;

-- name: PackageByName :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND name = @name;

-- name: PackageByID :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND id = @id;

-- name: ListPackages :many
SELECT p.*,
       (SELECT count(*) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS version_count,
       (SELECT max(v.version) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS latest_version
FROM agent_context_packages p
WHERE p.account_id = @account_id AND p.check_of IS NULL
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
-- Versions past the newest @keep that nothing still uses: not live or
-- previous live, not either side of an active canary or an unfinished
-- evaluation or suite, and not the version an app's or agent's binding pins.
SELECT v.version FROM agent_context_package_versions v
JOIN agent_context_packages p ON p.id = v.package_id
WHERE v.package_id = @package_id
  AND v.version IS DISTINCT FROM p.live_version
  AND v.version IS DISTINCT FROM p.previous_live_version
  AND NOT EXISTS (SELECT 1 FROM agent_context_canaries c
                  WHERE c.package_id = @package_id AND c.state = 'active' AND v.version IN (c.version, c.base_version))
  AND NOT EXISTS (SELECT 1 FROM agent_context_evaluations e
                  WHERE e.package_id = @package_id AND e.state IN ('pending', 'running') AND v.version IN (e.candidate_version, e.base_version))
  AND NOT EXISTS (SELECT 1 FROM agent_context_suites su
                  WHERE su.package_id = @package_id AND su.state IN ('pending', 'running') AND v.version IN (su.candidate_version, su.base_version))
  AND NOT EXISTS (SELECT 1 FROM agent_context_bindings b
                  WHERE b.account_id = p.account_id AND b.package = p.name AND b.version = v.version)
  AND NOT EXISTS (SELECT 1 FROM agent_context_agent_bindings b JOIN agents a ON a.id = b.agent_id AND a.state = 'active'
                  WHERE b.account_id = p.account_id AND b.package = p.name AND b.version = v.version)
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

-- name: InjectedResolutions :many
SELECT DISTINCT resolution_id FROM agent_context_run_events
 WHERE run_id = @run_id AND kind = 'inject' AND path = '' AND resolution_id IS NOT NULL;

-- name: InjectedRules :many
SELECT DISTINCT package, version, path FROM agent_context_run_events WHERE run_id = @run_id AND kind = 'inject' AND path <> '';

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

-- name: CountRunNeeds :one
SELECT count(*)::int FROM agent_context_needs WHERE account_id = @account_id AND run_key = @run_key;

-- name: CountOpenNeeds :one
SELECT count(*)::int FROM agent_context_needs WHERE account_id = @account_id AND status = 'open';

-- name: InsertNeed :one
INSERT INTO agent_context_needs (account_id, run_id, run_key, resolution_id, topic, topic_key, question, reason, status, hits)
VALUES (@account_id, @run_id, @run_key, sqlc.narg(resolution_id), @topic, @topic_key, @question, @reason, @status, @hits)
RETURNING id, created_at;

-- name: NeedGroups :many
SELECT topic_key, status,
  (array_agg(topic ORDER BY created_at DESC))[1]::text AS topic,
  count(*)::int AS needs,
  count(DISTINCT run_key)::int AS runs,
  (array_agg(question ORDER BY created_at DESC))[1:3]::text[] AS questions,
  min(created_at)::timestamptz AS first_at,
  max(created_at)::timestamptz AS last_at,
  max(answer_package)::text AS answer_package,
  max(answer_version)::int AS answer_version,
  max(answer_path)::text AS answer_path
FROM agent_context_needs
WHERE account_id = @account_id AND (@all_statuses::boolean OR status = @status)
GROUP BY topic_key, status
ORDER BY count(*) DESC, max(created_at) DESC
LIMIT @lim;

-- name: AnswerNeeds :execrows
UPDATE agent_context_needs
SET status = 'answered', answer_package = @answer_package, answer_version = @answer_version,
    answer_path = @answer_path, answered_at = now()
WHERE account_id = @account_id AND topic_key = @topic_key AND status = 'open';

-- name: DismissNeeds :execrows
UPDATE agent_context_needs SET status = 'dismissed'
WHERE account_id = @account_id AND topic_key = @topic_key AND status = 'open';

-- name: SweepNeeds :execrows
DELETE FROM agent_context_needs WHERE id IN (
  SELECT n.id FROM agent_context_needs n WHERE n.created_at < @cutoff::timestamptz ORDER BY n.created_at LIMIT @batch FOR UPDATE SKIP LOCKED);

-- name: VersionBodies :many
-- Every file of one version with its bytes, in path order.
SELECT f.path, b.body
FROM agent_context_version_files f
JOIN agent_context_blobs b ON b.account_id = f.account_id AND b.sha256 = f.sha256
WHERE f.package_id = @package_id AND f.version = @version
ORDER BY f.path;

-- name: CountPendingProposals :one
SELECT count(*)::int FROM agent_context_proposals WHERE account_id = @account_id AND status IN ('drafting', 'drafted');

-- name: InsertProposal :one
INSERT INTO agent_context_proposals (account_id, package_id, base_version, version, status, run_key, correction, path, draft_with, model)
VALUES (@account_id, @package_id, @base_version, sqlc.narg(version), @status, @run_key, @correction, @path, sqlc.narg(draft_with), @model)
RETURNING *;

-- name: GetProposal :one
SELECT * FROM agent_context_proposals WHERE id = @id AND package_id = @package_id;

-- name: ListProposals :many
SELECT * FROM agent_context_proposals WHERE package_id = @package_id ORDER BY created_at DESC LIMIT @lim;

-- name: SetProposalStatus :one
UPDATE agent_context_proposals
SET status = @status, version = coalesce(sqlc.narg(version), version), error_code = @error_code, updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetProposalPullRequest :one
UPDATE agent_context_proposals
SET pull_request_number = @pull_request_number, pull_request_url = @pull_request_url, updated_at = now()
WHERE id = @id RETURNING *;

-- name: BaseRuns :many
-- The runs that used one package version, most recent first.
SELECT r.run_key, count(*) OVER ()::int AS total
FROM agent_context_runs r
JOIN agent_context_resolutions res ON res.id = r.resolution_id
WHERE r.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version
ORDER BY r.last_at DESC
LIMIT @lim;

-- name: DraftedProposals :many
-- Proposals whose draft_with diff is in, oldest first, for apid to turn
-- into versions.
SELECT p.*, pkg.name AS package_name
FROM agent_context_proposals p JOIN agent_context_packages pkg ON pkg.id = p.package_id
WHERE p.status = 'drafted'
ORDER BY p.created_at LIMIT @lim
FOR UPDATE OF p SKIP LOCKED;

-- name: IntegrationIsAI :one
SELECT EXISTS (SELECT 1 FROM outbound_integrations
  WHERE id = @id AND account_id = @account_id AND ai_provider IS NOT NULL AND ai_provider <> '')::boolean;

-- name: AccountPlan :one
SELECT plan FROM accounts WHERE id = @id;

-- name: FinishDraft :exec
-- Only a proposal still drafted takes the result; a discard wins.
UPDATE agent_context_proposals
SET status = @status, version = sqlc.narg(version), error_code = @error_code, draft_diff = '', updated_at = now()
WHERE id = @id AND status = 'drafted';

-- name: CountEvaluationsSince :one
SELECT count(*)::int FROM agent_context_evaluations WHERE account_id = @account_id AND created_at >= @since::timestamptz;

-- name: InsertEvaluation :one
INSERT INTO agent_context_evaluations (account_id, package_id, base_version, candidate_version, judge_integration_id, judge_model,
  sample_size, max_loss_rate)
VALUES (@account_id, @package_id, @base_version, @candidate_version, @judge_integration_id, @judge_model, @sample_size, @max_loss_rate)
RETURNING *;

-- name: ListEvaluations :many
SELECT * FROM agent_context_evaluations WHERE package_id = @package_id ORDER BY created_at DESC LIMIT @lim;

-- name: GetEvaluation :one
SELECT * FROM agent_context_evaluations WHERE id = @id AND package_id = @package_id;

-- name: EvaluationItems :many
SELECT * FROM agent_context_evaluation_items WHERE evaluation_id = @evaluation_id ORDER BY n;

-- name: SweepEvaluations :execrows
DELETE FROM agent_context_evaluations WHERE id IN (
  SELECT e.id FROM agent_context_evaluations e
  WHERE e.state IN ('done', 'failed') AND e.created_at < @cutoff::timestamptz
  ORDER BY e.created_at LIMIT @batch FOR UPDATE SKIP LOCKED);

-- name: ProposalVersion :one
SELECT version FROM agent_context_proposals WHERE id = @id AND package_id = @package_id AND status IN ('ready', 'promoted');

-- name: EndCanaries :exec
-- Ends a package's active canary: stopped by its owner, or ended because
-- the live version moved.
UPDATE agent_context_canaries SET state = @state, decided_at = now() WHERE package_id = @package_id AND state = 'active';

-- name: InsertCanary :one
INSERT INTO agent_context_canaries (account_id, package_id, base_version, version, percent, max_success_rate_drop,
  max_tokens_increase_percent, max_cost_increase_percent, min_runs, min_runs_with_outcome)
VALUES (@account_id, @package_id, @base_version, @version, @percent, @max_success_rate_drop,
  @max_tokens_increase_percent, @max_cost_increase_percent, @min_runs, @min_runs_with_outcome)
RETURNING *;

-- name: LatestCanary :one
SELECT * FROM agent_context_canaries WHERE package_id = @package_id ORDER BY started_at DESC, id LIMIT 1;

-- name: LiveCanary :one
-- The active canary of a package by name, while its base is still live.
SELECT c.id, c.version, c.percent
FROM agent_context_canaries c JOIN agent_context_packages p ON p.id = c.package_id
WHERE p.account_id = @account_id AND p.name = @name AND c.state = 'active' AND c.base_version = p.live_version;

-- name: ActiveCanaries :many
SELECT * FROM agent_context_canaries WHERE state = 'active' ORDER BY started_at LIMIT @lim;

-- name: CanaryArms :many
-- Each arm's runs since the canary started: runs, runs with an outcome,
-- successes, tokens and cost.
SELECT res.root_version::int AS version, count(*)::bigint AS runs,
  count(o.run_id)::bigint AS runs_with_outcome,
  (count(o.run_id) FILTER (WHERE o.result = 'success'))::bigint AS successes,
  coalesce(sum(r.input_tokens + r.output_tokens), 0)::bigint AS tokens,
  coalesce(sum(r.cost_millicents), 0)::bigint AS cost_millicents
FROM agent_context_runs r
JOIN agent_context_resolutions res ON res.id = r.resolution_id
LEFT JOIN agent_context_run_outcomes o ON o.run_id = r.id
WHERE r.account_id = @account_id AND res.root_package_id = @package_id
  AND res.root_version IN (@base_version::int, @version::int) AND r.created_at >= @since::timestamptz
GROUP BY res.root_version;

-- name: RollBackCanary :execrows
UPDATE agent_context_canaries SET state = 'rolled_back', reason = @reason, decided_at = now() WHERE id = @id AND state = 'active';

-- ADR-20261027090019 §1–2: agent contexts.

-- name: CountContexts :one
-- Suite arm contexts (the reserved suite- prefix) live only as long as
-- their suite and are not counted against AgentContextsMax.
SELECT count(*)::int FROM agent_contexts WHERE account_id = @account_id AND deleted_at IS NULL AND name NOT LIKE 'suite-%';

-- name: InsertContext :one
INSERT INTO agent_contexts (account_id, name, description, sources, permissions, refresh)
VALUES (@account_id, @name, @description, @sources, @permissions, @refresh)
RETURNING *;

-- name: GetContext :one
SELECT * FROM agent_contexts WHERE account_id = @account_id AND name = @name AND deleted_at IS NULL;

-- name: GetContextByID :one
SELECT * FROM agent_contexts WHERE id = @id AND deleted_at IS NULL;

-- name: ListContexts :many
SELECT * FROM agent_contexts WHERE account_id = @account_id AND deleted_at IS NULL ORDER BY name;

-- name: UpdateContext :one
UPDATE agent_contexts SET description = @description, sources = @sources, permissions = @permissions,
  refresh = @refresh, updated_at = now()
WHERE id = @id AND deleted_at IS NULL
RETURNING *;

-- name: DeleteContext :execrows
-- A deleted context frees its name at once; its versions stay until
-- retention (rollout step 8) removes their images.
UPDATE agent_contexts SET deleted_at = now(), updated_at = now() WHERE id = @id AND deleted_at IS NULL;

-- name: CancelOpenBuilds :exec
UPDATE agent_context_builds SET state = 'failed', error_code = 'agent_context_deleted', error = 'the context was deleted',
  lease_until = NULL, finished_at = now()
WHERE context_id = @context_id AND state IN ('pending', 'resolving');

-- name: InsertBuild :one
-- At most one open build per context: a request while one is open returns
-- no row and the caller reads the open one. An open build that only a push
-- asked for becomes the request's, so that later pushes keep its version.
INSERT INTO agent_context_builds AS b (context_id, account_id, reason)
VALUES (@context_id, @account_id, @reason)
ON CONFLICT (context_id) WHERE state IN ('pending', 'resolving') DO UPDATE SET reason = excluded.reason WHERE b.reason = 'push'
RETURNING *;

-- name: PushBuildAccounts :many
-- githubd: the accounts with contexts that a push to the branch builds, for
-- it to decide which may use them.
SELECT DISTINCT a.id, a.plan FROM agent_contexts c JOIN accounts a ON a.id = c.account_id
JOIN github_installations i ON i.account_id = c.account_id AND i.installation_id = @installation_id::bigint
WHERE a.status = 'active' AND c.deleted_at IS NULL AND c.refresh = 'push'
  AND EXISTS (
    SELECT 1 FROM jsonb_array_elements(c.sources) s
    WHERE s->>'kind' = 'git' AND lower(s->>'repository') = lower(@repository::text) AND s->>'ref' = @branch::text
      AND COALESCE((s->>'installation_id')::bigint, 0) IN (0, @installation_id::bigint));

-- name: RequestPushBuilds :execrows
-- githubd: a push to a branch that contexts of the accounts with refresh =
-- push read. An open
-- build is handed out again: a replica resolving it may have read the
-- branch's head before the push, and it loses the build.
INSERT INTO agent_context_builds AS b (context_id, account_id, reason)
SELECT c.id, c.account_id, 'push' FROM agent_contexts c JOIN accounts a ON a.id = c.account_id
WHERE a.status = 'active' AND c.deleted_at IS NULL AND c.refresh = 'push' AND c.account_id = ANY(@accounts::uuid[])
  AND EXISTS (SELECT 1 FROM github_installations i WHERE i.account_id = c.account_id AND i.installation_id = @installation_id::bigint)
  AND EXISTS (
    SELECT 1 FROM jsonb_array_elements(c.sources) s
    WHERE s->>'kind' = 'git' AND lower(s->>'repository') = lower(@repository::text) AND s->>'ref' = @branch::text
      AND COALESCE((s->>'installation_id')::bigint, 0) IN (0, @installation_id::bigint))
ON CONFLICT (context_id) WHERE state IN ('pending', 'resolving') DO UPDATE SET state = 'pending', owner = '', lease_until = NULL;

-- name: SupersedePushVersions :exec
-- A push's version replaces older ones that only pushes asked for and no
-- builder has started, so quick pushes leave one image build waiting.
UPDATE agent_context_versions v SET status = 'retired'
WHERE v.context_id = @context_id AND v.version < @version AND v.status = 'building'
  AND v.build_attempts = 0 AND v.build_lease_until IS NULL
  AND EXISTS (SELECT 1 FROM agent_context_builds b WHERE b.id = @build_id AND b.reason = 'push')
  AND EXISTS (SELECT 1 FROM agent_context_builds b WHERE b.version_id = v.id)
  AND NOT EXISTS (SELECT 1 FROM agent_context_builds b WHERE b.version_id = v.id AND b.reason <> 'push');

-- name: OpenBuild :one
SELECT * FROM agent_context_builds WHERE context_id = @context_id AND state IN ('pending', 'resolving');

-- name: LatestBuild :one
SELECT * FROM agent_context_builds WHERE context_id = @context_id ORDER BY requested_at DESC, id LIMIT 1;

-- name: ListBuilds :many
SELECT * FROM agent_context_builds WHERE context_id = @context_id ORDER BY requested_at DESC, id LIMIT @lim;

-- name: ListContextVersions :many
SELECT * FROM agent_context_versions WHERE context_id = @context_id ORDER BY version DESC;

-- name: LatestContextVersion :one
SELECT * FROM agent_context_versions WHERE context_id = @context_id ORDER BY version DESC LIMIT 1;

-- name: ContextVersionByID :one
SELECT * FROM agent_context_versions WHERE id = @id;

-- name: ClaimBuild :one
-- agentd claims the oldest pending build, or one whose resolve lease lapsed.
UPDATE agent_context_builds b SET state = 'resolving', owner = @owner,
  lease_until = now() + make_interval(secs => @lease_seconds::int)
WHERE b.id = (
  SELECT q.id FROM agent_context_builds q JOIN agent_contexts c ON c.id = q.context_id
  WHERE (q.state = 'pending' OR (q.state = 'resolving' AND q.lease_until < now())) AND c.deleted_at IS NULL
  ORDER BY q.requested_at
  FOR UPDATE OF q SKIP LOCKED
  LIMIT 1)
RETURNING b.*;

-- name: FailBuild :execrows
UPDATE agent_context_builds SET state = 'failed', error_code = @error_code, error = @error, lease_until = NULL, finished_at = now()
WHERE id = @id AND owner = @owner AND state = 'resolving';

-- name: ResolveBuild :execrows
UPDATE agent_context_builds SET state = 'resolved', version_id = @version_id, reused = @reused, lease_until = NULL, finished_at = now()
WHERE id = @id AND owner = @owner AND state = 'resolving';

-- name: ContextVersionByDigest :one
SELECT * FROM agent_context_versions WHERE context_id = @context_id AND digest = @digest;

-- name: RebuildContextVersion :one
-- A failed or retired version asked for again builds again from its first
-- attempt: its failure may have passed (a registry outage, a lapsed lease),
-- and a retired version's images may be gone.
UPDATE agent_context_versions SET status = 'building', error_code = '', build_owner = '', build_attempts = 0,
  build_lease_until = NULL
WHERE id = @id AND status IN ('failed', 'retired')
RETURNING *;

-- name: NextContextVersion :one
SELECT (coalesce(max(version), 0) + 1)::int FROM agent_context_versions WHERE context_id = @context_id;

-- name: InsertContextVersion :one
INSERT INTO agent_context_versions (context_id, account_id, version, digest, base_image, revisions)
VALUES (@context_id, @account_id, @version, @digest, @base_image, @revisions)
ON CONFLICT (context_id, digest) DO NOTHING
RETURNING *;

-- name: ContextInstallation :one
-- The account's named GitHub installation, or its most recent one.
SELECT installation_id FROM github_installations
WHERE account_id = @account_id
  AND (sqlc.narg(installation_id)::bigint IS NULL OR installation_id = sqlc.narg(installation_id)::bigint)
ORDER BY sealed_at DESC LIMIT 1;

-- name: PackageLiveVersion :one
SELECT live_version FROM agent_context_packages WHERE account_id = @account_id AND name = @name;

-- name: PackageHasVersion :one
SELECT EXISTS (
  SELECT 1 FROM agent_context_package_versions v JOIN agent_context_packages p ON p.id = v.package_id
  WHERE p.account_id = @account_id AND p.name = @name AND v.version = @version)::bool;

-- name: ExpireBuilds :execrows
-- A build no agentd resolved within the expiry fails, so a context never
-- waits forever on a replica that is not running.
UPDATE agent_context_builds SET state = 'failed', error_code = 'agent_context_build_expired',
  error = 'no agentd replica resolved the build in time', lease_until = NULL, finished_at = now()
WHERE state IN ('pending', 'resolving') AND requested_at < @before::timestamptz;

-- name: SweepBuilds :execrows
DELETE FROM agent_context_builds WHERE finished_at < @before::timestamptz;

-- ADR-20261027090019 §2 step 3: builderd builds a version's images.

-- name: ClaimImageBuild :one
-- builderd claims the oldest building version of a live context, or one
-- whose build lease lapsed, at most AgentContextImageBuildAttempts times.
UPDATE agent_context_versions v SET build_owner = @owner, build_attempts = v.build_attempts + 1,
  build_lease_until = now() + make_interval(secs => @lease_seconds::int)
WHERE v.id = (
  SELECT q.id FROM agent_context_versions q JOIN agent_contexts c ON c.id = q.context_id
  WHERE q.status = 'building' AND c.deleted_at IS NULL
    AND (q.build_lease_until IS NULL OR q.build_lease_until < now())
    AND q.build_attempts < @max_attempts::int
  ORDER BY q.created_at
  FOR UPDATE OF q SKIP LOCKED
  LIMIT 1)
RETURNING v.*;

-- name: ExtendImageBuild :execrows
UPDATE agent_context_versions SET build_lease_until = now() + make_interval(secs => @lease_seconds::int)
WHERE id = @id AND build_owner = @owner AND status = 'building';

-- name: FinishImageBuild :execrows
UPDATE agent_context_versions SET status = 'ready', src_image_key = @src_image_key, deps_image_key = @deps_image_key,
  src_bytes = @src_bytes, deps_bytes = @deps_bytes, pkg_image_key = @pkg_image_key, pkg_bytes = @pkg_bytes,
  ready_at = now(), build_lease_until = NULL
WHERE id = @id AND build_owner = @owner AND status = 'building';

-- name: FailImageBuild :execrows
UPDATE agent_context_versions SET status = 'failed', error_code = @error_code, build_lease_until = NULL
WHERE id = @id AND build_owner = @owner AND status = 'building';

-- name: FailExhaustedImageBuilds :execrows
-- A version whose builds kept dying (the lease lapsed every time) fails.
UPDATE agent_context_versions SET status = 'failed', error_code = 'agent_context_build_interrupted', build_lease_until = NULL
WHERE status = 'building' AND build_attempts >= @max_attempts::int
  AND (build_lease_until IS NULL OR build_lease_until < now());

-- name: ContextImage :one
-- FOR SHARE waits for a retention sweep deleting the image, so a builder
-- never reuses a storage key the sweep is about to delete.
SELECT * FROM agent_context_images WHERE account_id = @account_id AND kind = @kind AND key = @key FOR SHARE;

-- name: InsertContextImage :exec
INSERT INTO agent_context_images (account_id, kind, key, storage_key, bytes)
VALUES (@account_id, @kind, @key, @storage_key, @bytes)
ON CONFLICT (account_id, kind, key) DO NOTHING;

-- ADR-20261027090019 §5 retention.

-- name: RetireContextVersions :execrows
-- A context keeps its newest AgentContextVersionsRetained ready versions
-- (at least one) plus any an unfinished run pinned. Older ready and failed
-- versions, and every version of a deleted context, are retired.
UPDATE agent_context_versions v SET status = 'retired', ready_at = NULL, error_code = '', build_lease_until = NULL
WHERE v.id IN (
  SELECT q.id FROM agent_context_versions q
  JOIN agent_contexts c ON c.id = q.context_id
  JOIN accounts a ON a.id = q.account_id
  WHERE (q.status IN ('ready', 'failed')
      OR (q.status = 'building' AND c.deleted_at IS NOT NULL AND (q.build_lease_until IS NULL OR q.build_lease_until < now())))
    AND NOT EXISTS (
      SELECT 1 FROM agent_run_contexts rc JOIN agent_runs r ON r.id = rc.run_id
      WHERE rc.version_id = q.id AND r.state NOT IN ('succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled'))
    AND (c.deleted_at IS NOT NULL OR (
      SELECT count(*) FROM agent_context_versions n
      WHERE n.context_id = q.context_id AND n.status = 'ready' AND n.version > q.version) >= greatest(coalesce((@keeps::jsonb ->> a.plan)::int, 1), 1))
  ORDER BY q.created_at
  LIMIT @lim
  FOR UPDATE OF q SKIP LOCKED);

-- name: OrphanContextImages :many
-- Images no ready version uses, in accounts with no version building (a
-- building version may be about to reuse one).
SELECT i.* FROM agent_context_images i
WHERE NOT EXISTS (SELECT 1 FROM agent_context_versions b WHERE b.account_id = i.account_id AND b.status = 'building')
  AND NOT EXISTS (SELECT 1 FROM agent_context_versions v WHERE v.account_id = i.account_id AND v.status = 'ready'
    AND i.storage_key IN (v.src_image_key, v.deps_image_key, v.pkg_image_key))
ORDER BY i.created_at
LIMIT @lim;

-- name: DeleteOrphanContextImage :one
-- The same guard as OrphanContextImages, checked again at delete time.
DELETE FROM agent_context_images i
WHERE i.account_id = @account_id AND i.kind = @kind AND i.key = @key
  AND NOT EXISTS (SELECT 1 FROM agent_context_versions b WHERE b.account_id = i.account_id AND b.status = 'building')
  AND NOT EXISTS (SELECT 1 FROM agent_context_versions v WHERE v.account_id = i.account_id AND v.status = 'ready'
    AND i.storage_key IN (v.src_image_key, v.deps_image_key, v.pkg_image_key))
RETURNING i.storage_key;

-- ADR-20261027090019 §3 step 4: agentd pins the version a run's VM gets.

-- name: RunContext :one
SELECT * FROM agent_run_contexts WHERE run_id = @run_id AND account_id = @account_id FOR UPDATE;

-- name: NewestReadyContextVersion :one
SELECT * FROM agent_context_versions WHERE context_id = @context_id AND status = 'ready' ORDER BY version DESC LIMIT 1;

-- name: ContextVersionByNumber :one
SELECT * FROM agent_context_versions WHERE context_id = @context_id AND version = @version;

-- name: PinRunContext :exec
UPDATE agent_run_contexts SET version_id = @version_id, pinned_at = now() WHERE run_id = @run_id;

-- ADR-20261218233807 §7.3 suite evaluations.

-- name: CountSuitesSince :one
-- Suites that start by themselves and those of pull request checks have
-- limits of their own.
SELECT count(*)::int FROM agent_context_suites s JOIN agent_context_packages p ON p.id = s.package_id
WHERE s.account_id = @account_id AND s.created_at >= @since::timestamptz AND s.automatic = @automatic AND p.check_of IS NULL;

-- name: InsertSuite :one
INSERT INTO agent_context_suites (account_id, package_id, base_version, candidate_version, checkpoint, runner, spec, trials,
  timeout_seconds, max_success_rate_drop, automatic, max_cost_millicents)
VALUES (@account_id, @package_id, @base_version, @candidate_version, @checkpoint, @runner, @spec, @trials,
  @timeout_seconds, @max_success_rate_drop, @automatic, @max_cost_millicents)
RETURNING *;

-- name: InsertSuiteTrial :exec
INSERT INTO agent_context_suite_trials (suite_id, n, task, arm, version, run_key)
VALUES (@suite_id, @n, @task, @arm, @version, @run_key);

-- name: ListSuites :many
SELECT * FROM agent_context_suites WHERE package_id = @package_id ORDER BY created_at DESC LIMIT @lim;

-- name: GetSuite :one
SELECT * FROM agent_context_suites WHERE id = @id AND package_id = @package_id;

-- name: SuiteTrials :many
SELECT * FROM agent_context_suite_trials WHERE suite_id = @suite_id ORDER BY n;

-- name: RequestSuiteCancel :one
-- A suite no worker has started ends at once; a running one is asked to
-- stop and its worker closes the sessions.
UPDATE agent_context_suites SET cancel_requested = true,
  state = CASE WHEN state = 'pending' THEN 'cancelled' ELSE state END,
  finished_at = CASE WHEN state = 'pending' THEN now() ELSE finished_at END
WHERE id = @id AND package_id = @package_id AND state IN ('pending', 'running')
RETURNING *;

-- name: CancelQueuedSuiteTrials :exec
UPDATE agent_context_suite_trials SET state = 'cancelled', outcome = 'cancelled', finished_at = now()
WHERE suite_id = @suite_id AND state = 'queued';

-- name: SweepSuites :execrows
DELETE FROM agent_context_suites WHERE id IN (
  SELECT s.id FROM agent_context_suites s
  WHERE s.finished_at IS NOT NULL AND s.finished_at < @cutoff::timestamptz
  ORDER BY s.finished_at LIMIT @batch);

-- The suite worker (apid).

-- name: ClaimSuiteTrial :one
-- One trial to step: a running one whose lease or step delay has passed,
-- else a queued one of a suite with a free trial slot, of a runner kind the
-- worker can serve (an apid without sessions or the agent API leaves those
-- trials to another). Locking the suite row keeps two workers from both
-- taking a suite's last slot.
UPDATE agent_context_suite_trials t
   SET owner = @owner, lease_until = now() + make_interval(secs => @lease_seconds::int), state = 'running',
       started_at = COALESCE(t.started_at, now()), phase = CASE WHEN t.phase = '' THEN 'provision' ELSE t.phase END
 WHERE (t.suite_id, t.n) = (
   SELECT c.suite_id, c.n
     FROM agent_context_suite_trials c
     JOIN agent_context_suites s ON s.id = c.suite_id
    WHERE s.state IN ('pending', 'running')
      AND ((s.runner = 'command' AND @commands::bool) OR (s.runner = 'agent' AND @agents::bool))
      AND ((c.state = 'running' AND (c.lease_until IS NULL OR c.lease_until < now()))
        OR (c.state = 'queued' AND NOT s.cancel_requested
            AND (SELECT count(*) FROM agent_context_suite_trials r WHERE r.suite_id = c.suite_id AND r.state = 'running') < @concurrent::int))
    ORDER BY (c.state = 'running') DESC, s.created_at, c.n
    LIMIT 1
    FOR UPDATE OF c, s SKIP LOCKED)
RETURNING t.*;

-- name: StartSuite :exec
UPDATE agent_context_suites SET state = 'running', started_at = now() WHERE id = @id AND state = 'pending';

-- name: SuiteForWork :one
SELECT sqlc.embed(s), p.name, p.check_of FROM agent_context_suites s JOIN agent_context_packages p ON p.id = s.package_id WHERE s.id = @id;

-- name: SaveSuiteTrial :execrows
-- Records a step and when the trial is next visited; zero rows means the
-- lease was lost.
UPDATE agent_context_suite_trials
   SET phase = @phase, outcome = @outcome, sandbox_id = @sandbox_id, handle = @handle, run_exit = @run_exit, check_exit = @check_exit,
       error = @error, lease_until = now() + make_interval(secs => @delay_seconds::int)
 WHERE suite_id = @suite_id AND n = @n AND owner = @owner AND state = 'running';

-- name: FinishSuiteTrial :execrows
-- Ends a trial with its outcome and its context run's usage. A hosted agent's
-- trial keeps its handle, the ID of its run, which is also its context run's.
UPDATE agent_context_suite_trials t
   SET state = @state, outcome = @state, phase = '', handle = CASE WHEN s.runner = 'agent' THEN t.handle ELSE '' END,
       run_exit = @run_exit, check_exit = @check_exit, error = @error, lease_until = NULL, finished_at = now(),
       input_tokens = COALESCE((SELECT r.input_tokens FROM agent_context_runs r WHERE r.account_id = s.account_id
                                   AND r.run_key = CASE WHEN s.runner = 'agent' THEN 'agent-run:' || t.handle ELSE t.run_key END), 0),
       cost_millicents = COALESCE((SELECT r.cost_millicents FROM agent_context_runs r WHERE r.account_id = s.account_id
                                      AND r.run_key = CASE WHEN s.runner = 'agent' THEN 'agent-run:' || t.handle ELSE t.run_key END), 0)
  FROM agent_context_suites s
 WHERE s.id = t.suite_id AND t.suite_id = @suite_id AND t.n = @n AND t.owner = @owner AND t.state = 'running';

-- name: SuitesOverLimit :many
-- Open suites whose trials cost what their limit allows, or more.
SELECT s.id, s.package_id FROM agent_context_suites s
 WHERE s.state IN ('pending', 'running') AND s.max_cost_millicents > 0 AND NOT s.cancel_requested
   AND s.max_cost_millicents <= (
     SELECT COALESCE(sum(r.cost_millicents), 0) FROM agent_context_suite_trials t
       JOIN agent_context_runs r ON r.account_id = s.account_id
        AND r.run_key = CASE WHEN s.runner = 'agent' THEN 'agent-run:' || t.handle ELSE t.run_key END
      WHERE t.suite_id = s.id)
 ORDER BY s.created_at LIMIT @lim;

-- name: SetSuiteError :exec
-- Why a suite is being cancelled.
UPDATE agent_context_suites SET error_code = @error_code WHERE id = @id;

-- name: SuitesToFinish :many
-- Started suites with no trial left to run.
SELECT s.* FROM agent_context_suites s
 WHERE s.state IN ('pending', 'running')
   AND (s.state = 'running' OR s.cancel_requested)
   AND NOT EXISTS (SELECT 1 FROM agent_context_suite_trials t WHERE t.suite_id = s.id AND t.state IN ('queued', 'running'))
 ORDER BY s.created_at LIMIT @lim;

-- name: FinishSuite :execrows
UPDATE agent_context_suites SET state = @state, pass = @pass, error_code = @error_code, finished_at = now()
 WHERE id = @id AND state IN ('pending', 'running');

-- ADR-20261218233807 amendment 10: packages that follow a branch.

-- name: CountGitSources :one
SELECT count(*)::int FROM agent_context_git_sources WHERE account_id = @account_id AND name <> @name;

-- name: GetGitSource :one
SELECT sqlc.embed(s), sqlc.embed(y) FROM agent_context_git_sources s
JOIN agent_context_git_syncs y ON y.account_id = s.account_id AND y.name = s.name AND y.pr_number = 0
WHERE s.account_id = @account_id AND s.name = @name;

-- name: GitSourceBefore :one
-- What a new declaration of a source changes: the place it reads, and
-- whether versions become live now.
SELECT (lower(repository) <> lower(@repository::text) OR branch <> @branch::text OR path <> @path::text)::boolean AS moved,
       (@live::boolean AND NOT live)::boolean AS now_live
FROM agent_context_git_sources WHERE account_id = @account_id AND name = @name FOR UPDATE;

-- name: UpsertGitSource :exec
-- A source forgets what it synced when reset is set.
INSERT INTO agent_context_git_sources AS s (account_id, name, installation_id, repository, branch, path, live)
VALUES (@account_id, @name, @installation_id, @repository, @branch, @path, @live)
ON CONFLICT (account_id, name) DO UPDATE SET installation_id = excluded.installation_id, repository = excluded.repository,
  branch = excluded.branch, path = excluded.path, live = excluded.live, updated_at = now(),
  synced_commit = CASE WHEN @reset::boolean THEN '' ELSE s.synced_commit END,
  synced_kind = CASE WHEN @reset::boolean THEN '' ELSE s.synced_kind END,
  synced_reads = CASE WHEN @reset::boolean THEN '{}' ELSE s.synced_reads END,
  synced_version = CASE WHEN @reset::boolean THEN NULL ELSE s.synced_version END,
  synced_at = CASE WHEN @reset::boolean THEN NULL ELSE s.synced_at END;

-- name: DeleteGitSyncs :exec
-- The branch's sync, and with pull_requests also theirs.
DELETE FROM agent_context_git_syncs WHERE account_id = @account_id AND name = @name AND (pr_number = 0 OR @pull_requests::boolean);

-- name: DeleteGitSource :execrows
DELETE FROM agent_context_git_sources WHERE account_id = @account_id AND name = @name;

-- name: RequestGitSync :execrows
-- The branch request of one source, by its owner.
INSERT INTO agent_context_git_syncs AS y (account_id, name)
SELECT s.account_id, s.name FROM agent_context_git_sources s WHERE s.account_id = @account_id AND s.name = @name
ON CONFLICT (account_id, name, pr_number) DO UPDATE SET seq = y.seq + 1, attempts = 0, run_after = now(),
  state = CASE WHEN y.state = 'running' THEN 'running' ELSE 'pending' END, finished_at = NULL, error_code = '', error = '';

-- name: AdoptGitSources :many
-- An account that installs the GitHub App again gets a new installation. Its
-- sources whose own installation is gone move to one that has the repository.
UPDATE agent_context_git_sources s SET installation_id = i.installation_id, updated_at = now()
FROM github_installations i
WHERE i.installation_id = @installation_id AND i.account_id = s.account_id AND s.installation_id <> i.installation_id
  AND lower(s.repository) = ANY(@repositories::text[])
  AND NOT EXISTS (SELECT 1 FROM github_installations o WHERE o.account_id = s.account_id AND o.installation_id = s.installation_id)
RETURNING s.account_id, s.name;

-- name: RequestGitSyncs :execrows
-- githubd: a push to, or a pull request into, a branch that packages follow.
INSERT INTO agent_context_git_syncs AS y (account_id, name, pr_number, commit_sha)
SELECT s.account_id, s.name, @pr_number::int, @commit_sha::text FROM agent_context_git_sources s
WHERE s.installation_id = @installation_id AND lower(s.repository) = lower(@repository::text) AND s.branch = @branch
  -- A closed pull request only matters to a check that still runs.
  AND (NOT @closed::boolean OR EXISTS (SELECT 1 FROM agent_context_checks c
       WHERE c.account_id = s.account_id AND c.package = s.name AND c.pr_number = @pr_number::int AND c.state = 'running'))
ON CONFLICT (account_id, name, pr_number) DO UPDATE SET commit_sha = excluded.commit_sha, seq = y.seq + 1, attempts = 0, run_after = now(),
  state = CASE WHEN y.state = 'running' THEN 'running' ELSE 'pending' END, finished_at = NULL, error_code = '', error = '';

-- name: ClaimGitSync :one
UPDATE agent_context_git_syncs y SET state = 'running', owner = @owner, attempts = y.attempts + 1,
  lease_until = now() + make_interval(secs => @lease_seconds::int)
FROM (
  SELECT q.account_id, q.name, q.pr_number FROM agent_context_git_syncs q
  WHERE (q.state = 'pending' AND q.run_after <= now()) OR (q.state = 'running' AND q.lease_until < now())
  ORDER BY q.run_after
  FOR UPDATE SKIP LOCKED
  LIMIT 1) due
WHERE y.account_id = due.account_id AND y.name = due.name AND y.pr_number = due.pr_number
RETURNING y.*;

-- name: GitSourceForWork :one
SELECT sqlc.embed(s), a.plan FROM agent_context_git_sources s JOIN accounts a ON a.id = s.account_id
WHERE s.account_id = @account_id AND s.name = @name;

-- name: HeldGitSync :one
-- The source of a branch sync that its worker still holds, and the digest of
-- the version the last sync left. A changed or removed source takes its
-- syncs with it.
SELECT s.live, s.synced_version, v.digest AS synced_digest
FROM agent_context_git_syncs y
JOIN agent_context_git_sources s ON s.account_id = y.account_id AND s.name = y.name
LEFT JOIN agent_context_packages p ON p.account_id = s.account_id AND p.name = s.name
LEFT JOIN agent_context_package_versions v ON v.package_id = p.id AND v.version = s.synced_version
WHERE y.account_id = @account_id AND y.name = @name AND y.pr_number = 0 AND y.owner = @owner AND y.state = 'running'
FOR UPDATE OF y;

-- name: FinishGitSync :execrows
-- A request that came in while the sync ran (seq moved) runs again.
UPDATE agent_context_git_syncs SET
  state = CASE WHEN seq = @seq THEN @state::text ELSE 'pending' END,
  finished_at = CASE WHEN seq = @seq THEN now() END,
  error_code = CASE WHEN seq = @seq THEN @error_code::text ELSE '' END,
  error = CASE WHEN seq = @seq THEN @error::text ELSE '' END,
  commented = commented OR @commented::boolean, owner = '', lease_until = NULL, run_after = now()
WHERE account_id = @account_id AND name = @name AND pr_number = @pr_number AND owner = @owner AND state = 'running';

-- name: RetryGitSync :execrows
UPDATE agent_context_git_syncs SET state = 'pending', owner = '', lease_until = NULL,
  run_after = now() + make_interval(secs => @delay_seconds::int), error_code = @error_code, error = @error
WHERE account_id = @account_id AND name = @name AND pr_number = @pr_number AND owner = @owner AND state = 'running';

-- name: RecordGitSynced :exec
UPDATE agent_context_git_sources SET synced_commit = @synced_commit, synced_kind = @synced_kind,
  synced_reads = @synced_reads::text[], synced_version = @synced_version, synced_at = now()
WHERE account_id = @account_id AND name = @name;

-- name: SweepGitSyncs :execrows
DELETE FROM agent_context_git_syncs y USING (
  SELECT account_id, name, pr_number FROM agent_context_git_syncs
  WHERE finished_at < @cutoff::timestamptz AND pr_number > 0
  ORDER BY finished_at LIMIT @batch FOR UPDATE SKIP LOCKED) old
WHERE y.account_id = old.account_id AND y.name = old.name AND y.pr_number = old.pr_number;

-- name: UpsertAgentBinding :one
INSERT INTO agent_context_agent_bindings (agent_id, account_id, package, version)
SELECT a.id, a.account_id, @package::text, @version::int FROM agents a
 WHERE a.account_id = @account_id AND a.name = @name AND a.state = 'active'
ON CONFLICT (agent_id) DO UPDATE SET package = EXCLUDED.package, version = EXCLUDED.version, updated_at = now()
RETURNING package, version, updated_at;

-- name: DeleteAgentBinding :execrows
DELETE FROM agent_context_agent_bindings b USING agents a
 WHERE a.id = b.agent_id AND b.account_id = @account_id AND a.name = @name AND a.state = 'active';

-- name: ListAgentBindings :many
SELECT a.name, b.package, b.version, b.updated_at
  FROM agent_context_agent_bindings b JOIN agents a ON a.id = b.agent_id
 WHERE b.account_id = @account_id AND a.state = 'active'
 ORDER BY a.name;

-- name: DeleteAgentBindingsForPackage :exec
DELETE FROM agent_context_agent_bindings WHERE account_id = @account_id AND package = @package;

-- name: RecordAgentRunOutcomes :execrows
-- A finished agent run's context run gets its outcome from the run's state,
-- unless someone recorded one. Runs quiet for longer than since are done.
INSERT INTO agent_context_run_outcomes (run_id, result, note)
SELECT r.id, CASE a.state WHEN 'succeeded' THEN 'success' WHEN 'cancelled' THEN 'abandoned' ELSE 'failure' END,
       'agent run ' || a.state
  FROM agent_context_runs r
  JOIN agent_runs a ON a.account_id = r.account_id
   AND a.id = CASE WHEN r.run_key ~ '^agent-run:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN substr(r.run_key, 11)::uuid END
 WHERE r.source = 'agent_run' AND r.last_at > @since::timestamptz
   AND a.state IN ('succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled')
   AND NOT EXISTS (SELECT 1 FROM agent_context_run_outcomes o WHERE o.run_id = r.id)
 ORDER BY r.last_at LIMIT @lim
ON CONFLICT (run_id) DO NOTHING;

-- ADR-20261218233807 amendment 11: checks on pull requests.

-- name: SetGitChecks :execrows
UPDATE agent_context_git_sources SET checks = @checks, updated_at = now() WHERE account_id = @account_id AND name = @name;

-- name: GitChecks :one
SELECT checks FROM agent_context_git_sources WHERE account_id = @account_id AND name = @name;

-- name: HeldPullRequestSync :one
-- The source of a pull request sync that its worker still holds.
SELECT sqlc.embed(s) FROM agent_context_git_syncs y
JOIN agent_context_git_sources s ON s.account_id = y.account_id AND s.name = y.name
WHERE y.account_id = @account_id AND y.name = @name AND y.pr_number = @pr_number AND y.owner = @owner AND y.state = 'running'
FOR UPDATE OF y;

-- name: InsertCheckPackage :one
INSERT INTO agent_context_packages (account_id, name, description, check_of)
VALUES (@account_id, @name, @description, @check_of::text)
RETURNING *;

-- name: InsertCheck :exec
INSERT INTO agent_context_checks (account_id, package, installation_id, repository, pr_number, commit_sha, inputs_digest,
  scratch_package_id, suite_id, state, conclusion, title, summary, result, max_cost_millicents, finished_at)
VALUES (@account_id, @package, @installation_id, @repository, @pr_number, @commit_sha, @inputs_digest,
  sqlc.narg('scratch_package_id'), sqlc.narg('suite_id'), @state::text, @conclusion, @title, @summary, @result, @max_cost_millicents,
  CASE WHEN @state::text = 'done' THEN now() END);

-- name: LatestCheck :one
SELECT * FROM agent_context_checks WHERE account_id = @account_id AND package = @package AND pr_number = @pr_number
ORDER BY created_at DESC, id LIMIT 1;

-- name: CheckWithInputs :one
-- An earlier verdict of the pull request on the same package contents and
-- suite.
SELECT * FROM agent_context_checks WHERE account_id = @account_id AND package = @package AND pr_number = @pr_number
  AND inputs_digest = @inputs_digest AND conclusion IN ('success', 'failure')
ORDER BY created_at DESC LIMIT 1;

-- name: ChecksCost :one
-- What the pull request's checks have cost so far, open suites included.
-- A suite that moved to a newer commit is on the check of each.
SELECT COALESCE(sum(s.cost), 0)::bigint FROM (
  SELECT max(c.cost_millicents) AS cost FROM agent_context_checks c
  WHERE c.account_id = @account_id AND c.package = @package AND c.pr_number = @pr_number
  GROUP BY COALESCE(c.suite_id, c.id)) s;

-- name: CountCheckSuitesSince :one
SELECT count(DISTINCT suite_id)::int FROM agent_context_checks WHERE account_id = @account_id AND suite_id IS NOT NULL AND created_at >= @since::timestamptz;

-- name: RefreshCheckCosts :exec
-- The model cost of every check whose scratch package still exists.
UPDATE agent_context_checks c SET cost_millicents = u.cost
FROM (
  SELECT k.id, COALESCE(sum(r.cost_millicents), 0)::bigint AS cost
    FROM agent_context_packages p
    JOIN agent_context_checks k ON k.scratch_package_id = p.id
    JOIN agent_context_suite_trials t ON t.suite_id = k.suite_id
    JOIN agent_context_suites s ON s.id = t.suite_id
    JOIN agent_context_runs r ON r.account_id = k.account_id
     AND r.run_key = CASE WHEN s.runner = 'agent' THEN 'agent-run:' || t.handle ELSE t.run_key END
   WHERE p.check_of IS NOT NULL
   GROUP BY k.id) u
WHERE c.id = u.id AND c.cost_millicents < u.cost;

-- name: RunningChecks :many
-- One page of every account's running checks, after the ID the last one ended
-- with.
SELECT * FROM agent_context_checks WHERE state = 'running' AND id > @after ORDER BY id LIMIT @lim;

-- name: RunningChecksOf :many
-- A package's running checks; pr_number 0 means those of every pull request.
SELECT * FROM agent_context_checks
WHERE account_id = @account_id AND package = @package AND state = 'running' AND (@pr_number::int = 0 OR pr_number = @pr_number::int);

-- name: SuiteByID :one
SELECT * FROM agent_context_suites WHERE id = @id;

-- name: FinishCheck :execrows
UPDATE agent_context_checks SET state = 'done', conclusion = @conclusion, title = @title, summary = @summary, result = @result,
  finished_at = now(), seq = seq + 1, delivery_attempts = 0, deliver_after = now()
WHERE id = @id AND state = 'running';

-- name: ListChecks :many
SELECT * FROM agent_context_checks WHERE account_id = @account_id AND package = @package ORDER BY created_at DESC, id LIMIT @lim;

-- name: GetCheck :one
SELECT * FROM agent_context_checks WHERE account_id = @account_id AND package = @package AND id = @id;

-- name: UnusedCheckPackages :many
-- Scratch packages whose suite has ended and whose check has its result.
SELECT p.* FROM agent_context_packages p
WHERE p.check_of IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM agent_context_suites s WHERE s.package_id = p.id AND s.state IN ('pending', 'running'))
  AND NOT EXISTS (SELECT 1 FROM agent_context_checks c WHERE c.account_id = p.account_id AND c.package = p.check_of
                  AND c.scratch_package_id = p.id AND c.state = 'running')
ORDER BY p.created_at LIMIT @lim;

-- name: SweepChecks :execrows
DELETE FROM agent_context_checks WHERE id IN (
  SELECT id FROM agent_context_checks WHERE finished_at < @cutoff::timestamptz ORDER BY finished_at LIMIT @batch FOR UPDATE SKIP LOCKED);

-- githubd: delivery of the checks to GitHub.

-- name: ClaimCheckDelivery :one
-- Leases one check whose newest state GitHub does not have yet.
UPDATE agent_context_checks c SET delivery_attempts = c.delivery_attempts + 1,
  deliver_after = now() + make_interval(secs => @lease_seconds::int)
FROM (
  SELECT id FROM agent_context_checks WHERE delivered_seq < seq AND deliver_after <= now()
  ORDER BY deliver_after FOR UPDATE SKIP LOCKED LIMIT 1) due
WHERE c.id = due.id
RETURNING c.*;

-- name: SaveCheckDelivery :exec
-- A state recorded while this one was sent is due at once.
UPDATE agent_context_checks SET check_run_id = GREATEST(check_run_id, @check_run_id), delivered_seq = GREATEST(delivered_seq, @delivered_seq),
  deliver_after = now(), delivery_attempts = 0
WHERE id = @id;

-- name: DelayCheckDelivery :exec
UPDATE agent_context_checks SET deliver_after = now() + make_interval(secs => @delay_seconds::int) WHERE id = @id AND seq = @seq;

-- ADR-20261218233807 amendment 13: search by meaning.

-- name: EmbeddingIntegration :one
SELECT coalesce(ai_provider, '')::text AS provider FROM outbound_integrations WHERE id = @id AND account_id = @account_id;

-- name: PutSemanticSearch :exec
INSERT INTO agent_context_semantic_search (package_id, account_id, integration_id, model)
VALUES (@package_id, @account_id, @integration_id, @model)
ON CONFLICT (package_id) DO UPDATE SET integration_id = excluded.integration_id, model = excluded.model, updated_at = now();

-- name: GetSemanticSearch :one
SELECT * FROM agent_context_semantic_search WHERE package_id = @package_id;

-- name: SemanticSearchByName :one
SELECT s.* FROM agent_context_semantic_search s JOIN agent_context_packages p ON p.id = s.package_id
WHERE p.account_id = @account_id AND p.name = @name;

-- name: DeleteSemanticSearch :execrows
DELETE FROM agent_context_semantic_search WHERE package_id = @package_id;

-- name: RequestEmbeddings :execrows
-- Asks for texts that have no vector, again for one that failed long enough
-- ago, and notes once a day that a vector is still used. ON CONFLICT locks
-- every row it meets, so rows that need nothing are left out first: a search
-- waits for no other, nor for the worker. The rest are locked in the order
-- the worker uses.
INSERT INTO agent_context_embeddings AS e (integration_id, model, kind, sha256, account_id, query)
SELECT @integration_id, @model, @kind, w.sha, @account_id, @query FROM unnest(@shas::text[]) AS w(sha)
WHERE NOT EXISTS (
  SELECT 1 FROM agent_context_embeddings k
  WHERE k.integration_id = @integration_id AND k.model = @model AND k.kind = @kind AND k.sha256 = w.sha
    AND NOT (k.state = 'failed' AND k.updated_at < now() - make_interval(secs => @retry_seconds::int))
    AND NOT (k.state = 'done' AND k.used_at < now() - interval '1 day'))
ORDER BY w.sha
ON CONFLICT (integration_id, model, kind, sha256) DO UPDATE SET used_at = now(),
  state = CASE WHEN e.state = 'failed' THEN 'pending' ELSE e.state END,
  attempts = CASE WHEN e.state = 'failed' THEN 0 ELSE e.attempts END,
  updated_at = CASE WHEN e.state = 'failed' THEN now() ELSE e.updated_at END
WHERE (e.state = 'failed' AND e.updated_at < now() - make_interval(secs => @retry_seconds::int))
   OR (e.state = 'done' AND e.used_at < now() - interval '1 day');

-- name: NotifyEmbedding :exec
SELECT pg_notify('agent_context_embedding', @kind::text);

-- name: EmbeddingStates :many
SELECT sha256, state, error_code FROM agent_context_embeddings
WHERE integration_id = @integration_id AND model = @model AND kind = @kind AND sha256 = ANY(@shas::text[]);

-- name: FileVectors :many
SELECT sha256, dimensions, lines, vectors FROM agent_context_embeddings
WHERE integration_id = @integration_id AND model = @model AND kind = 'file' AND state = 'done' AND sha256 = ANY(@shas::text[]);

-- name: QueryVector :one
SELECT state, vectors FROM agent_context_embeddings
WHERE integration_id = @integration_id AND model = @model AND kind = 'query' AND sha256 = @sha256;

-- name: SweepEmbeddings :execrows
DELETE FROM agent_context_embeddings e USING (
  SELECT integration_id, model, kind, sha256 FROM agent_context_embeddings
  WHERE used_at < CASE kind WHEN 'query' THEN @query_cutoff::timestamptz ELSE @file_cutoff::timestamptz END
  ORDER BY used_at LIMIT @batch FOR UPDATE SKIP LOCKED) old
WHERE e.integration_id = old.integration_id AND e.model = old.model AND e.kind = old.kind AND e.sha256 = old.sha256;

-- name: UsageRuns :many
-- The newest runs of one root version, grouped by the resolution they pinned:
-- a version has several once a dependency it follows moved.
WITH picked AS MATERIALIZED (
  SELECT r.id, r.resolution_id, r.input_tokens + r.output_tokens AS tokens, r.cost_millicents
  FROM agent_context_resolutions res JOIN agent_context_runs r ON r.resolution_id = res.id
  WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version
    AND r.created_at >= @since::timestamptz
  ORDER BY r.created_at DESC, r.id DESC LIMIT @lim)
SELECT res.id AS resolution_id, res.body, count(*)::bigint AS runs, count(o.run_id)::bigint AS runs_with_outcome,
  (count(o.run_id) FILTER (WHERE o.result = 'success'))::bigint AS successes,
  coalesce(sum(p.tokens), 0)::bigint AS tokens, coalesce(sum(p.cost_millicents), 0)::bigint AS cost_millicents
FROM picked p
JOIN agent_context_resolutions res ON res.id = p.resolution_id
LEFT JOIN agent_context_run_outcomes o ON o.run_id = p.id
GROUP BY res.id;

-- name: UsageFiles :many
-- What the runs UsageRuns counts read and got injected, by pinned resolution
-- and file. An inject event without a path names a resolution: it sent every
-- pinned file. One with a path is a rule that joined the run, which later
-- calls get too. Runs that got the same set of resolutions are counted
-- together, so a file list is read once and not for every run.
WITH picked AS MATERIALIZED (
  SELECT r.id, r.resolution_id
  FROM agent_context_resolutions res JOIN agent_context_runs r ON r.resolution_id = res.id
  WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version
    AND r.created_at >= @since::timestamptz
  ORDER BY r.created_at DESC, r.id DESC LIMIT @lim),
events AS MATERIALIZED (
  SELECT e.run_id, e.kind, e.resolution_id, e.package, e.version, e.path, count(*) AS n, max(e.created_at) AS last_at
  FROM picked p JOIN agent_context_run_events e ON e.run_id = p.id
  WHERE e.kind IN ('read', 'inject')
  GROUP BY e.run_id, e.kind, e.resolution_id, e.package, e.version, e.path),
rules AS (
  SELECT * FROM (
    SELECT e.run_id, e.package, e.version, e.path, e.created_at AS last_at,
      count(*) FILTER (WHERE e.path = '') OVER (PARTITION BY e.run_id, e.resolution_id ORDER BY e.seq DESC) AS later
    FROM agent_context_run_events e
    WHERE e.kind = 'inject' AND e.run_id IN (SELECT run_id FROM events WHERE kind = 'inject' AND path <> '')) j
  WHERE j.path <> ''),
runs AS MATERIALIZED (
  SELECT p.id, p.resolution_id, o.run_id IS NOT NULL AS has_outcome, coalesce(o.result = 'success', false) AS success,
    coalesce(s.sent, '{}') AS sent
  FROM picked p LEFT JOIN agent_context_run_outcomes o ON o.run_id = p.id
  LEFT JOIN (SELECT e.run_id, array_agg(DISTINCT e.resolution_id ORDER BY e.resolution_id) AS sent FROM events e
    WHERE e.kind = 'inject' AND e.path = '' AND e.resolution_id IS NOT NULL GROUP BY e.run_id) s ON s.run_id = p.id),
sent_runs AS (
  SELECT resolution_id, sent, count(*) AS runs, count(*) FILTER (WHERE has_outcome) AS runs_with_outcome, count(*) FILTER (WHERE success) AS successes
  FROM runs WHERE sent <> '{}' GROUP BY resolution_id, sent),
sent_calls AS (
  SELECT r.resolution_id, r.sent, e.resolution_id AS sent_id, sum(e.n) AS calls, max(e.last_at) AS last_at
  FROM runs r JOIN events e ON e.run_id = r.id AND e.kind = 'inject' AND e.path = '' AND e.resolution_id IS NOT NULL
  GROUP BY r.resolution_id, r.sent, e.resolution_id),
pinned AS MATERIALIZED (
  SELECT res.id, (f.value->>'package')::text AS package, (f.value->>'version')::integer AS version, (f.value->>'path')::text AS path
  FROM agent_context_resolutions res CROSS JOIN LATERAL jsonb_array_elements(res.body->'files') f
  WHERE res.id IN (SELECT sent_id FROM sent_calls) AND (f.value->>'pinned')::boolean),
sent_files AS MATERIALIZED (
  SELECT c.resolution_id, c.sent, f.package, f.version, f.path, sum(c.calls) AS calls, max(c.last_at) AS last_at
  FROM sent_calls c JOIN pinned f ON f.id = c.sent_id
  GROUP BY c.resolution_id, c.sent, f.package, f.version, f.path),
own AS (
  SELECT run_id, package, version, path, sum(injected) AS injected, sum(reads) AS reads, max(last_at) AS last_at
  FROM (
    SELECT e.run_id, e.package, e.version, e.path, 0::bigint AS injected, e.n AS reads, e.last_at FROM events e WHERE e.kind = 'read'
    UNION ALL
    SELECT r.run_id, r.package, r.version, r.path, 1 + r.later, 0::bigint, r.last_at FROM rules r) u
  GROUP BY run_id, package, version, path),
used AS (
  SELECT f.resolution_id, f.package, f.version, f.path, s.runs, s.runs_with_outcome, s.successes, s.runs AS runs_injected,
    f.calls AS calls_injected, 0::bigint AS runs_read, f.last_at
  FROM sent_files f JOIN sent_runs s ON s.resolution_id = f.resolution_id AND s.sent = f.sent
  UNION ALL
  -- A run that also got the file with a resolution is counted above.
  SELECT r.resolution_id, o.package, o.version, o.path, count(*) FILTER (WHERE f.path IS NULL),
    count(*) FILTER (WHERE f.path IS NULL AND r.has_outcome), count(*) FILTER (WHERE f.path IS NULL AND r.success),
    count(*) FILTER (WHERE f.path IS NULL AND o.injected > 0), sum(o.injected), count(*) FILTER (WHERE o.reads > 0), max(o.last_at)
  FROM own o JOIN runs r ON r.id = o.run_id
  LEFT JOIN sent_files f ON f.resolution_id = r.resolution_id AND f.sent = r.sent AND f.package = o.package AND f.version = o.version AND f.path = o.path
  GROUP BY r.resolution_id, o.package, o.version, o.path)
SELECT u.resolution_id::uuid AS resolution_id, u.package::text AS package, u.version::integer AS version, u.path::text AS path,
  sum(u.runs)::bigint AS runs, sum(u.runs_with_outcome)::bigint AS runs_with_outcome, sum(u.successes)::bigint AS successes,
  sum(u.runs_injected)::bigint AS runs_injected, sum(u.calls_injected)::bigint AS calls_injected,
  sum(u.runs_read)::bigint AS runs_read, max(u.last_at)::timestamptz AS last_at
FROM used u
GROUP BY u.resolution_id, u.package, u.version, u.path;

-- name: UsageNeeds :many
-- The open needs of the runs UsageRuns counts, by topic.
WITH picked AS MATERIALIZED (
  SELECT r.id
  FROM agent_context_resolutions res JOIN agent_context_runs r ON r.resolution_id = res.id
  WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version
    AND r.created_at >= @since::timestamptz
  ORDER BY r.created_at DESC, r.id DESC LIMIT @runs_lim)
SELECT n.topic_key, max(n.topic)::text AS topic, count(*)::bigint AS needs, count(DISTINCT n.run_key)::bigint AS runs
FROM agent_context_needs n
WHERE n.account_id = @account_id AND n.status = 'open' AND n.run_id IN (SELECT id FROM picked)
GROUP BY n.topic_key ORDER BY count(*) DESC, n.topic_key LIMIT @lim;

-- ADR-20261218233807 amendment 15: suggested fixes.

-- name: SuggestionFailures :many
-- The failed runs of one root version, those with a reason first, newest
-- first. An agent run's outcome is recorded without its message, so that is
-- read from the run.
SELECT f.run_key, f.reason::text AS reason, count(*) OVER ()::bigint AS total, (count(*) FILTER (WHERE f.reason <> '') OVER ())::bigint AS explained
FROM (
  SELECT r.run_key, r.last_at, left(CASE WHEN a.id IS NOT NULL AND o.note LIKE 'agent run %' THEN coalesce(a.outcome_message, '') ELSE o.note END, 500) AS reason
  FROM agent_context_resolutions res
  JOIN agent_context_runs r ON r.resolution_id = res.id
  JOIN agent_context_run_outcomes o ON o.run_id = r.id AND o.result = 'failure'
  LEFT JOIN agent_runs a ON a.account_id = r.account_id
    AND a.id = CASE WHEN r.run_key ~ '^agent-run:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN substr(r.run_key, 11)::uuid END
  WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version) f
ORDER BY (f.reason <> '') DESC, f.last_at DESC, f.run_key LIMIT @lim;

-- name: SuggestionNeeds :many
-- The open needs of a package's runs, any version, by topic.
SELECT n.topic_key, max(n.topic)::text AS topic,
  (array_agg(n.question ORDER BY n.created_at DESC))[1:3]::text[] AS questions,
  (array_agg(DISTINCT n.run_key))[1:20]::text[] AS run_keys
FROM agent_context_needs n JOIN agent_context_resolutions res ON res.id = n.resolution_id
WHERE n.account_id = @account_id AND n.status = 'open' AND res.root_package_id = @package_id
GROUP BY n.topic_key ORDER BY count(*) DESC, n.topic_key LIMIT @lim;

-- name: CapturedTurns :one
-- How many calls of a root version a test can replay, and what one uses: the
-- mean of the largest calls, as many as a test replays, so a test of any of
-- them uses no more.
SELECT count(*)::bigint AS turns,
  ceil(coalesce(avg(c.input_tokens) FILTER (WHERE c.by_input <= @largest::bigint), 0))::bigint AS input_tokens,
  ceil(coalesce(avg(c.output_tokens) FILTER (WHERE c.by_output <= @largest), 0))::bigint AS output_tokens,
  ceil(coalesce(avg(c.cost_millicents) FILTER (WHERE c.by_cost <= @largest), 0))::bigint AS cost_millicents
FROM (
  SELECT t.input_tokens, t.output_tokens, t.cost_millicents,
    row_number() OVER (ORDER BY t.input_tokens DESC) AS by_input,
    row_number() OVER (ORDER BY t.output_tokens DESC) AS by_output,
    row_number() OVER (ORDER BY t.cost_millicents DESC) AS by_cost
  FROM agent_context_resolutions res
  JOIN agent_context_runs r ON r.resolution_id = res.id
  JOIN agent_context_turns t ON t.run_id = r.id
  WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND res.root_version = @version
    AND t.content_kept AND t.created_at >= @since::timestamptz) c;

-- name: CountSuggestionsSince :one
SELECT count(*)::int FROM agent_context_suggestions WHERE account_id = @account_id AND created_at >= @since::timestamptz;

-- name: OpenSuggestion :one
SELECT EXISTS (SELECT 1 FROM agent_context_suggestions WHERE package_id = @package_id AND state IN ('pending', 'answered'))::boolean;

-- name: InsertSuggestion :one
INSERT INTO agent_context_suggestions (account_id, package_id, base_version, integration_id, model, fixes_max, test_samples, failures, questions, evidence)
VALUES (@account_id, @package_id, @base_version, @integration_id, @model, @fixes_max, @test_samples, @failures, @questions, @evidence)
RETURNING *;

-- name: GetSuggestion :one
SELECT * FROM agent_context_suggestions WHERE id = @id AND package_id = @package_id;

-- name: SuggestionFixes :many
SELECT * FROM agent_context_suggestion_fixes WHERE suggestion_id = @suggestion_id ORDER BY n;

-- name: AnsweredSuggestions :many
-- Requests whose fixes are in, for apid to turn into proposals.
SELECT id FROM agent_context_suggestions WHERE state = 'answered' ORDER BY created_at LIMIT @lim;

-- name: LockAnsweredSuggestion :one
SELECT * FROM agent_context_suggestions WHERE id = @id AND state = 'answered' FOR UPDATE SKIP LOCKED;

-- name: FinishSuggestion :exec
UPDATE agent_context_suggestions SET state = 'done', evidence = '{}', drafts = '[]', finished_at = now() WHERE id = @id;

-- name: InsertSuggestionFix :exec
INSERT INTO agent_context_suggestion_fixes (suggestion_id, n, proposal_id, reason, run_keys, topics, test_state)
VALUES (@suggestion_id, @n, @proposal_id, @reason, @run_keys, @topics, @test_state);

-- name: UntestedFixes :many
-- Fixes whose proposal is drafted and whose test has not started.
SELECT f.suggestion_id, f.n, s.account_id, s.integration_id, s.model, s.test_samples, s.base_version, pkg.name AS package_name,
  p.id AS proposal_id, coalesce(p.version, 0)::int AS version, p.base_version AS proposal_base,
  coalesce(pkg.live_version, 0)::int AS live_version
FROM agent_context_suggestion_fixes f
JOIN agent_context_suggestions s ON s.id = f.suggestion_id
JOIN agent_context_proposals p ON p.id = f.proposal_id AND p.status = 'ready'
JOIN agent_context_packages pkg ON pkg.id = p.package_id
WHERE f.test_state = 'waiting'
ORDER BY s.created_at, f.n LIMIT @lim;

-- name: SetFixTest :execrows
UPDATE agent_context_suggestion_fixes SET test_state = @test_state, evaluation_id = sqlc.narg(evaluation_id), test_error = @test_error
WHERE proposal_id = @proposal_id AND test_state = 'waiting';

-- name: ProposalFix :one
SELECT * FROM agent_context_suggestion_fixes WHERE proposal_id = @proposal_id;

-- name: AnswerPackageNeeds :execrows
-- AnswerNeeds for the needs of one package's runs, any version.
UPDATE agent_context_needs n
SET status = 'answered', answer_package = @answer_package, answer_version = @answer_version,
    answer_path = @answer_path, answered_at = now()
FROM agent_context_resolutions res
WHERE res.id = n.resolution_id AND res.root_package_id = @package_id
  AND n.account_id = @account_id AND n.topic_key = @topic_key AND n.status = 'open';

-- name: MoveFix :exec
-- A redrafted fix is a new proposal with a test of its own.
UPDATE agent_context_suggestion_fixes f SET proposal_id = @proposal_id, evaluation_id = NULL, test_error = '',
  test_state = CASE WHEN s.test_samples > 0 THEN 'waiting' ELSE 'skipped' END
FROM agent_context_suggestions s WHERE s.id = f.suggestion_id AND f.proposal_id = @old_proposal_id;

-- name: SweepSuggestions :execrows
DELETE FROM agent_context_suggestions WHERE id IN (
  SELECT s.id FROM agent_context_suggestions s WHERE s.finished_at < @cutoff::timestamptz ORDER BY s.finished_at LIMIT @batch FOR UPDATE SKIP LOCKED);

-- ADR-20261218233807 amendment 18: saved tests.

-- name: PutSavedTests :exec
-- Saving again while the tests run by themselves keeps the time that started.
INSERT INTO agent_context_saved_tests (package_id, suite, max_cost_millicents, automatic_since)
VALUES (@package_id, @suite, @max_cost_millicents, CASE WHEN @automatic::boolean THEN now() END)
ON CONFLICT (package_id) DO UPDATE SET suite = excluded.suite, max_cost_millicents = excluded.max_cost_millicents,
  automatic_since = CASE WHEN @automatic::boolean THEN COALESCE(agent_context_saved_tests.automatic_since, now()) END, updated_at = now();

-- name: SavedTests :one
SELECT * FROM agent_context_saved_tests WHERE package_id = @package_id;

-- name: SetSavedSuite :exec
UPDATE agent_context_saved_tests SET suite = @suite, updated_at = now() WHERE package_id = @package_id;

-- name: DeleteSavedTests :execrows
DELETE FROM agent_context_saved_tests WHERE package_id = @package_id;

-- name: UntestedProposals :many
-- Ready proposals made since their package's tests run by themselves, still
-- on the live version.
SELECT p.id, p.account_id, p.base_version, p.version::int AS version, k.id AS package_id, k.name AS package, t.suite, t.max_cost_millicents
FROM agent_context_saved_tests t
JOIN agent_context_packages k ON k.id = t.package_id
JOIN agent_context_proposals p ON p.package_id = k.id
WHERE t.automatic_since IS NOT NULL AND p.created_at >= t.automatic_since AND p.status = 'ready' AND p.version IS NOT NULL
  AND p.tests_state = '' AND p.base_version = k.live_version
ORDER BY p.created_at, p.id LIMIT @lim;

-- name: SetProposalTests :execrows
UPDATE agent_context_proposals SET tests_state = @tests_state::text, tests_error = @tests_error WHERE id = @id AND tests_state = '';

-- name: SuiteOfVersions :one
-- The newest suite that compared a candidate with a base version.
SELECT * FROM agent_context_suites WHERE package_id = @package_id AND base_version = @base_version AND candidate_version = @candidate_version
ORDER BY created_at DESC, id LIMIT 1;

-- name: OpenAutomaticSuites :many
SELECT id FROM agent_context_suites WHERE package_id = @package_id AND automatic AND state IN ('pending', 'running');

-- name: FailedRuns :many
-- The newest failed runs that used any version of a package, with why, and
-- the hosted agent of an agent run.
SELECT r.run_key, res.root_version, r.last_at, COALESCE(g.name, '')::text AS agent,
  left(CASE WHEN a.id IS NOT NULL AND o.note LIKE 'agent run %' THEN coalesce(a.outcome_message, '') ELSE o.note END, 500)::text AS reason
FROM agent_context_resolutions res
JOIN agent_context_runs r ON r.resolution_id = res.id
JOIN agent_context_run_outcomes o ON o.run_id = r.id AND o.result = 'failure'
LEFT JOIN agent_runs a ON a.account_id = r.account_id
  AND a.id = CASE WHEN r.run_key ~ '^agent-run:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN substr(r.run_key, 11)::uuid END
LEFT JOIN agents g ON g.id = a.agent_id
WHERE res.account_id = @account_id AND res.root_package_id = @package_id AND r.run_key NOT LIKE 'suite-%'
ORDER BY r.last_at DESC, r.run_key LIMIT @lim;
