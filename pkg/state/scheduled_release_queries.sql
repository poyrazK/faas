-- ADR-20261021152201: scheduled releases.

-- name: CancelPendingScheduledReleasesForApp :many
-- Ends the app's pending schedule before another one is recorded.
UPDATE scheduled_releases
   SET state = 'cancelled',
       outcome_code = sqlc.arg(outcome_code)::text,
       outcome_detail = sqlc.arg(outcome_detail)::text,
       updated_at = sqlc.arg(now)::timestamptz
 WHERE app_id = sqlc.arg(app_id)::uuid AND state = 'scheduled'
RETURNING *;

-- name: InsertScheduledRelease :one
INSERT INTO scheduled_releases (
  id, account_id, app_id, deployment_id, release_at, canary, notify_channel_ids,
  override_freeze, override_freeze_ids, scheduled_by, scheduled_by_account_id, scheduled_by_key_id,
  cache_plan_version, cache_failure_policy, cache_start_candidate, created_at, updated_at
)
VALUES (
  sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(deployment_id)::uuid,
  sqlc.arg(release_at)::timestamptz, sqlc.narg(canary)::jsonb, sqlc.arg(notify_channel_ids)::uuid[],
  sqlc.arg(override_freeze)::text, sqlc.arg(override_freeze_ids)::uuid[], sqlc.arg(scheduled_by)::text,
  sqlc.narg(scheduled_by_account_id)::uuid, sqlc.narg(scheduled_by_key_id)::uuid,
  sqlc.arg(cache_plan_version)::text, sqlc.arg(cache_failure_policy)::text, sqlc.arg(cache_start_candidate)::boolean,
  sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
)
RETURNING *;

-- name: GetScheduledRelease :one
SELECT sqlc.embed(sr), d.revision
  FROM scheduled_releases sr
  JOIN deployments d ON d.id = sr.deployment_id
 WHERE sr.id = sqlc.arg(id)::uuid;

-- name: GetLatestScheduledReleaseForDeployment :one
SELECT sqlc.embed(sr), d.revision
  FROM scheduled_releases sr
  JOIN deployments d ON d.id = sr.deployment_id
 WHERE sr.deployment_id = sqlc.arg(deployment_id)::uuid
 ORDER BY sr.created_at DESC, sr.id DESC
 LIMIT 1;

-- name: ListScheduledReleases :many
-- Pending schedules first, soonest first; then the rest, newest first.
SELECT sqlc.embed(sr), d.revision
  FROM scheduled_releases sr
  JOIN deployments d ON d.id = sr.deployment_id
 WHERE sr.account_id = sqlc.arg(account_id)::uuid
   AND (sqlc.narg(app_id)::uuid IS NULL OR sr.app_id = sqlc.narg(app_id)::uuid)
 ORDER BY (sr.state <> 'scheduled'),
          CASE WHEN sr.state = 'scheduled' THEN sr.release_at END,
          sr.updated_at DESC, sr.id
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ListDueScheduledReleases :many
SELECT sqlc.embed(sr), d.revision
  FROM scheduled_releases sr
  JOIN deployments d ON d.id = sr.deployment_id
 WHERE sr.state = 'scheduled' AND sr.release_at <= sqlc.arg(now)::timestamptz
   AND (sqlc.narg(after_release_at)::timestamptz IS NULL OR
        (sr.release_at, sr.id) > (sqlc.narg(after_release_at)::timestamptz, sqlc.narg(after_id)::uuid))
 ORDER BY sr.release_at, sr.id
 LIMIT sqlc.arg(max_rows)::integer;

-- name: FinishScheduledRelease :one
-- Ends a pending schedule without starting it; a schedule that is no longer
-- pending returns no row.
UPDATE scheduled_releases
   SET state = sqlc.arg(state)::text,
       outcome_code = sqlc.arg(outcome_code)::text,
       outcome_detail = sqlc.arg(outcome_detail)::text,
       updated_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled'
RETURNING *;

-- name: LockScheduledRelease :one
SELECT * FROM scheduled_releases WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: MarkScheduledReleaseStarted :exec
UPDATE scheduled_releases
   SET state = 'started', started_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz,
       cache_outcome = sqlc.arg(cache_outcome)::text, cache_detail = sqlc.arg(cache_detail)::text,
       cache_used_prestage = sqlc.arg(cache_used_prestage)::boolean,
       cache_cutover_delay_reason = coalesce(nullif(cache_cutover_delay_reason, ''), sqlc.arg(delay_reason)::text)
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled';

-- name: ClaimScheduledCachePreparation :execrows
UPDATE scheduled_releases
   SET cache_claim_id = sqlc.arg(claim_id)::uuid,
       cache_claim_until = clock_timestamp() + interval '45 seconds'
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_plan_version <> ''
   AND release_at <= sqlc.arg(due_at)::timestamptz
   AND (NOT cache_start_candidate OR cache_candidate_start IN ('already_running', 'started', 'failed'))
   AND (cache_claim_until IS NULL OR cache_claim_until <= clock_timestamp());

-- name: ReleaseScheduledCachePreparationClaim :exec
UPDATE scheduled_releases SET cache_claim_id = NULL, cache_claim_until = NULL
 WHERE id = sqlc.arg(id)::uuid AND cache_claim_id = sqlc.arg(claim_id)::uuid AND state = 'scheduled';

-- name: ListScheduledCachePrestages :many
SELECT sqlc.embed(sr), d.revision
FROM scheduled_releases sr JOIN deployments d ON d.id = sr.deployment_id
WHERE sr.state = 'scheduled' AND sr.cache_plan_version <> '' AND sr.cache_prestage_attempt_id IS NULL
  AND sr.release_at > sqlc.arg(now)::timestamptz AND sr.release_at <= sqlc.arg(window_end)::timestamptz
  AND (NOT sr.cache_start_candidate OR sr.cache_candidate_start IN ('already_running', 'started'))
  AND d.status = 'live' AND d.traffic_percent = 0 AND d.deleted_at IS NULL
ORDER BY sr.release_at, sr.id
LIMIT sqlc.arg(max_rows)::integer;

-- name: ClaimScheduledCachePrestage :execrows
UPDATE scheduled_releases
   SET cache_claim_id = sqlc.arg(claim_id)::uuid, cache_prestage_attempt_id = sqlc.arg(claim_id)::uuid,
       cache_claim_until = least(release_at + interval '2 seconds', clock_timestamp() + interval '25 seconds')
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_plan_version <> ''
   AND cache_prestage_attempt_id IS NULL AND release_at > greatest(sqlc.arg(now)::timestamptz, clock_timestamp())
   AND release_at <= sqlc.arg(window_end)::timestamptz
   AND (NOT cache_start_candidate OR cache_candidate_start IN ('already_running', 'started'))
   AND (cache_claim_until IS NULL OR cache_claim_until <= clock_timestamp());

-- name: ReadScheduledCacheStage :one
SELECT p.edge_stage_id, p.expires_at, sr.cache_plan_version,
       coalesce(p.edge_attempt_id = sr.cache_prestage_attempt_id AND p.prepared_at <= sr.release_at, false)::boolean AS prestaged
FROM response_cache_preparations p JOIN scheduled_releases sr ON sr.id = p.scheduled_release_id
WHERE sr.id = sqlc.arg(id)::uuid AND sr.state = 'scheduled' AND p.app_id = sr.app_id AND p.deployment_id = sr.deployment_id
  AND p.publication_id IS NULL AND p.edge_stage_id IS NOT NULL AND p.promotion_only
  AND (p.edge_attempt_id = sr.cache_prestage_attempt_id OR p.edge_attempt_id = sr.cache_claim_id);

-- name: RecordScheduledCacheCutoverDelay :exec
UPDATE scheduled_releases SET cache_cutover_delay_reason = sqlc.arg(reason)::text
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_plan_version <> '' AND cache_cutover_delay_reason = '';

-- name: ListScheduledCacheCandidateStarts :many
SELECT sqlc.embed(sr), d.revision
  FROM scheduled_releases sr
  JOIN deployments d ON d.id = sr.deployment_id
 WHERE sr.state = 'scheduled' AND sr.cache_start_candidate AND sr.cache_candidate_start = ''
   AND d.status = 'live' AND d.traffic_percent = 0
   AND sr.release_at <= sqlc.arg(before_or_at)::timestamptz
 ORDER BY sr.release_at, sr.id
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ClaimScheduledCacheCandidateStart :execrows
UPDATE scheduled_releases
   SET cache_claim_id = sqlc.arg(claim_id)::uuid,
       cache_claim_until = clock_timestamp() + interval '35 seconds',
       cache_candidate_start = 'starting'
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_start_candidate
   AND cache_candidate_start = '' AND release_at <= sqlc.arg(before_or_at)::timestamptz
   AND (cache_claim_until IS NULL OR cache_claim_until <= clock_timestamp());

-- name: ValidateScheduledCacheCandidateStart :one
SELECT EXISTS (
    SELECT 1 FROM scheduled_releases
    WHERE id = sqlc.arg(id)::uuid AND app_id = sqlc.arg(app_id)::uuid
      AND deployment_id = sqlc.arg(deployment_id)::uuid AND state = 'scheduled'
      AND cache_start_candidate AND cache_candidate_start = 'starting'
      AND cache_claim_id = sqlc.arg(claim_id)::uuid AND cache_claim_until > clock_timestamp()
      AND cache_plan_version = sqlc.arg(plan_version)::text
)::boolean AS allowed;

-- name: RecordScheduledCacheCandidateStart :execrows
UPDATE scheduled_releases
   SET cache_candidate_start = sqlc.arg(result)::text,
       cache_candidate_start_detail = sqlc.arg(detail)::text,
       cache_claim_id = NULL, cache_claim_until = NULL
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_candidate_start = 'starting'
   AND cache_claim_id = sqlc.arg(claim_id)::uuid AND cache_claim_until > clock_timestamp();

-- name: ExpireScheduledCacheCandidateStart :execrows
UPDATE scheduled_releases
   SET cache_candidate_start = 'failed', cache_candidate_start_detail = sqlc.arg(detail)::text,
       cache_claim_id = NULL, cache_claim_until = NULL
 WHERE id = sqlc.arg(id)::uuid AND state = 'scheduled' AND cache_candidate_start = 'starting'
   AND cache_claim_until <= clock_timestamp();

-- name: ReadScheduledStartDeployment :one
SELECT traffic_percent, canary_total_steps FROM deployments WHERE id = sqlc.arg(id)::uuid;

-- name: StampScheduledCanaryStart :exec
-- Stamps the canary ladder on a parked release that just took its first
-- stage's traffic.
UPDATE deployments
   SET traffic_percent_explicit = false,
       canary_preset = sqlc.arg(canary_preset)::text,
       canary_stages = sqlc.narg(canary_stages)::jsonb,
       canary_total_steps = sqlc.arg(canary_total_steps)::integer,
       canary_step = 0,
       canary_step_started_at = sqlc.arg(now)::timestamptz,
       rollout_state = 'rolling_out',
       rollout_started_at = sqlc.arg(now)::timestamptz,
       rollout_completed_at = NULL
 WHERE id = sqlc.arg(id)::uuid;

-- name: StampScheduledCutoverStart :exec
-- Completes the rollout of a parked release that just took all traffic.
UPDATE deployments
   SET traffic_percent_explicit = false,
       rollout_state = 'complete',
       rollout_started_at = sqlc.arg(now)::timestamptz,
       rollout_completed_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid;
