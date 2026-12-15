-- name: FindComparisonRepairMerge :many
SELECT review.id
FROM pr_preview_production_reviews review
JOIN apps parent ON parent.id = review.app_id
WHERE review.app_id = sqlc.arg(app_id)
  AND review.account_id = parent.account_id
  AND review.org_id IS NOT DISTINCT FROM parent.org_id
  AND review.binding_id = parent.github_install_binding_id
  AND review.installation_id = parent.github_install_id
  AND review.production_branch = parent.github_production_branch
  AND (parent.github_repo_id IS NULL OR review.repository_id = parent.github_repo_id)
  AND lower(review.repository) = lower(sqlc.arg(repository)::text)
  AND review.preview_commit_sha = sqlc.arg(fix_commit)
  AND EXISTS (
    SELECT 1
    FROM api_sandbox_runs run
    JOIN apps sandbox ON sandbox.id = run.sandbox_app_id
    WHERE run.source_deployment_id = review.preview_deployment_id
      AND sandbox.account_id = review.account_id
      AND sandbox.org_id IS NOT DISTINCT FROM review.org_id
      AND sandbox.manifest #>> '{api_sandbox_replay,comparison_id}' = sqlc.arg(comparison_id)::text
      AND sandbox.manifest #>> '{api_sandbox_replay,preview_app_id}' = review.preview_app_id::text
  )
ORDER BY review.id LIMIT 2;

-- name: LockComparisonRepairPromotionReview :one
SELECT review.id
FROM pr_preview_production_reviews review
JOIN api_sandbox_comparisons comparison ON comparison.id = sqlc.arg(comparison_id)
JOIN apps parent ON parent.id = review.app_id
WHERE review.id = sqlc.arg(review_id)
  AND review.app_id = sqlc.arg(app_id)
  AND review.account_id = parent.account_id
  AND review.org_id IS NOT DISTINCT FROM parent.org_id
  AND review.binding_id = parent.github_install_binding_id
  AND review.installation_id = parent.github_install_id
  AND review.production_branch = parent.github_production_branch
  AND (parent.github_repo_id IS NULL OR review.repository_id = parent.github_repo_id)
  AND lower(review.repository) = lower(parent.github_repo_full_name)
  AND review.pr_number = sqlc.arg(pr_number)
  AND review.candidate_deployment_id = sqlc.arg(deployment_id)
  AND review.preview_deployment_id = sqlc.arg(preview_deployment_id)
  AND review.preview_commit_sha = sqlc.arg(fix_commit)
  AND comparison.repair_draft->>'fix_commit' = review.preview_commit_sha
  AND comparison.repair_draft->>'base_branch' = review.production_branch
FOR SHARE OF review, comparison;

-- name: LatestComparisonRepairPromotionAttempt :one
SELECT attempt_id FROM deployment_promotion_receipts
WHERE app_id = sqlc.arg(app_id) AND deployment_id = sqlc.arg(deployment_id)
  AND incident_repair_check #>> '{target,from_comparison}' = sqlc.arg(comparison_id)::text
ORDER BY accepted_at DESC, attempt_id DESC LIMIT 1;

-- name: ListComparisonRolloutOutcomes :many
-- The traffic transition is fixed per attempt. Final GET evidence can arrive later.
WITH transitions AS (
    SELECT app_id, attempt_id, rollout_state, finished_at
    FROM comparison_rollout_transitions WHERE app_id = sqlc.arg(app_id)::uuid
    UNION ALL
    SELECT app_id, attempt_id, rollout_state, finished_at
    FROM saved_preview_rollout_transitions WHERE app_id = sqlc.arg(app_id)::uuid
)
SELECT r.attempt_id, r.deployment_id::text AS deployment_id, r.expected_serving_deployment_id,
       r.serving_verification, coalesce(r.incident_repair_check, jsonb_build_object(
           'staged_preview_check_id', r.serving_verification->>'staged_preview_check_id', 'path', r.production_check_path))::jsonb AS incident_repair_check,
       r.accepted_at, t.rollout_state, t.finished_at,
       coalesce(i.id::text, si.id::text, '')::text AS investigation_id,
       coalesce(i.enqueued_at, si.enqueued_at)::timestamptz AS enqueued_at,
       coalesce(i.completed_at, si.completed_at)::timestamptz AS completed_at,
       coalesce(i.evidence, si.evidence)::jsonb AS investigation_evidence
FROM transitions t
JOIN deployment_promotion_receipts r USING (app_id, attempt_id)
LEFT JOIN comparison_rollout_investigations i USING (app_id, attempt_id)
LEFT JOIN saved_preview_rollout_investigations si USING (app_id, attempt_id)
CROSS JOIN LATERAL (SELECT CASE WHEN t.rollout_state = 'aborted' THEN 'aborted'
    WHEN r.serving_verification ? 'staged_preview_check_id' THEN r.serving_verification->'production'->>'status'
    ELSE r.serving_verification->'repairs'->(r.incident_repair_check #>> '{target,from_comparison}')->>'status'
    END AS outcome) result
WHERE result.outcome IN ('verified', 'failed', 'aborted')
  AND (sqlc.arg(status)::text = '' OR result.outcome = sqlc.arg(status)::text)
  AND (sqlc.arg(attempt_id)::text = '' OR t.attempt_id = sqlc.arg(attempt_id)::text)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR
      (t.finished_at, t.attempt_id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_attempt)::text))
ORDER BY t.finished_at DESC, t.attempt_id DESC
LIMIT sqlc.arg(page_limit)::int;

-- name: CompleteProductionPromotionCheck :execrows
UPDATE deployment_promotion_receipts
SET incident_repair_verify_after = NULL, production_verify_after = NULL,
    serving_verification = jsonb_set(serving_verification, sqlc.arg(proof_slot)::text[], sqlc.arg(proof)::jsonb)
WHERE app_id = sqlc.arg(app_id)::uuid AND attempt_id = sqlc.arg(attempt_id)::text
  AND (CASE WHEN cardinality(sqlc.arg(proof_slot)::text[]) = 1 THEN production_verify_after
            ELSE incident_repair_verify_after END) = sqlc.arg(lease_until)::timestamptz
  AND sqlc.arg(lease_until)::timestamptz > clock_timestamp()
  AND (serving_verification #> sqlc.arg(proof_slot)::text[])->>'status' = 'pending';

-- name: LockComparisonRolloutNotificationApp :one
SELECT id FROM apps WHERE id = sqlc.arg(app_id)::uuid FOR KEY SHARE;

-- name: ReadComparisonRolloutCompletion :one
SELECT r.deployment_id::text AS deployment_id, t.finished_at,
       coalesce(r.incident_repair_check->>'path', '')::text AS path
FROM comparison_rollout_transitions t
JOIN deployment_promotion_receipts r USING (app_id, attempt_id)
WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.attempt_id = sqlc.arg(attempt_id)::text
  AND t.rollout_state = 'complete'
  AND r.incident_repair_check #>> '{target,rollout}' = 'balanced';

-- name: EnqueueComparisonRolloutOutcome :exec
SELECT enqueue_comparison_rollout_outcome(current_schema(),
    sqlc.arg(app_id)::uuid, sqlc.arg(attempt_id)::text, sqlc.arg(outcome)::text, sqlc.arg(proof)::jsonb);

-- name: EnqueueComparisonRolloutInvestigation :exec
INSERT INTO comparison_rollout_investigations (app_id, attempt_id)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(attempt_id)::text)
ON CONFLICT (app_id, attempt_id) DO NOTHING;

-- name: ClaimComparisonRolloutInvestigations :many
WITH replay_due AS (
    SELECT app_id, attempt_id, collect_after, false AS saved_preview
    FROM comparison_rollout_investigations
    WHERE collect_after <= now()
    ORDER BY collect_after, app_id, attempt_id
    LIMIT sqlc.arg(batch_limit)::int
    FOR UPDATE SKIP LOCKED
), preview_due AS (
    SELECT app_id, attempt_id, collect_after, true AS saved_preview
    FROM saved_preview_rollout_investigations
    WHERE collect_after <= now()
    ORDER BY collect_after, app_id, attempt_id
    LIMIT sqlc.arg(batch_limit)::int
    FOR UPDATE SKIP LOCKED
), due AS (
    SELECT * FROM replay_due
    UNION ALL
    SELECT * FROM preview_due
    ORDER BY collect_after, app_id, attempt_id
    LIMIT sqlc.arg(batch_limit)::int
), replay AS (
    UPDATE comparison_rollout_investigations i
    SET collect_after = now() + interval '45 seconds'
    FROM due WHERE i.app_id = due.app_id AND i.attempt_id = due.attempt_id AND NOT due.saved_preview
    RETURNING i.app_id::text AS app_id, i.attempt_id, i.enqueued_at, i.collect_after, false AS saved_preview
), preview AS (
    UPDATE saved_preview_rollout_investigations i
    SET collect_after = now() + interval '45 seconds'
    FROM due WHERE i.app_id = due.app_id AND i.attempt_id = due.attempt_id AND due.saved_preview
    RETURNING i.app_id::text AS app_id, i.attempt_id, i.enqueued_at, i.collect_after, true AS saved_preview
)
SELECT * FROM replay
UNION ALL
SELECT * FROM preview;

-- name: CompleteComparisonRolloutInvestigation :one
WITH replay AS (
    UPDATE comparison_rollout_investigations
    SET collect_after = NULL, completed_at = clock_timestamp(), evidence = sqlc.arg(evidence)::jsonb
    WHERE NOT sqlc.arg(saved_preview)::boolean
      AND app_id = sqlc.arg(app_id)::uuid AND attempt_id = sqlc.arg(attempt_id)::text
      AND collect_after = sqlc.arg(lease_until)::timestamptz AND collect_after > clock_timestamp()
    RETURNING 1
), preview AS (
    UPDATE saved_preview_rollout_investigations
    SET collect_after = NULL, completed_at = clock_timestamp(), evidence = sqlc.arg(evidence)::jsonb
    WHERE sqlc.arg(saved_preview)::boolean
      AND app_id = sqlc.arg(app_id)::uuid AND attempt_id = sqlc.arg(attempt_id)::text
      AND collect_after = sqlc.arg(lease_until)::timestamptz AND collect_after > clock_timestamp()
    RETURNING 1
)
SELECT (EXISTS (SELECT 1 FROM replay) OR EXISTS (SELECT 1 FROM preview))::boolean AS completed;

-- name: SubscribeAppWebhookToRolloutOutcomes :one
WITH target AS (
    SELECT id, enabled, delivery_format, event_filter
    FROM app_webhooks
    WHERE id = sqlc.arg(webhook_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
      AND account_id = sqlc.arg(account_id)::uuid AND scope = 'app'
      AND NOT starts_with(target_url, sqlc.arg(reserved_url_prefix)::text)
    FOR UPDATE
), changed AS (
    UPDATE app_webhooks h SET event_filter = array_append(t.event_filter, 'rollout.outcome.recorded'),
        updated_at = clock_timestamp()
    FROM target t
    WHERE h.id = t.id AND t.enabled AND t.delivery_format <> 'datadog'
      AND cardinality(t.event_filter) BETWEEN 1 AND sqlc.arg(filter_limit)::integer - 1
      AND NOT ('rollout.outcome.recorded' = ANY(t.event_filter))
    RETURNING h.id
)
SELECT (CASE WHEN NOT t.enabled THEN 'disabled'
    WHEN t.delivery_format = 'datadog' THEN 'unsupported_format'
    WHEN c.id IS NOT NULL THEN 'subscribed'
    WHEN cardinality(t.event_filter) = 0 OR 'rollout.outcome.recorded' = ANY(t.event_filter) THEN 'already_subscribed'
    ELSE 'filter_full' END)::text AS result
FROM target t LEFT JOIN changed c ON c.id = t.id;
