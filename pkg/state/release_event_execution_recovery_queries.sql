-- name: ReleaseEventExecutionRecoveryWindow :one
SELECT failed.id, failed.deployment_id, failed.opened_at, failed.closed_at,
       restored.id AS restored_window_id, restored.deployment_id AS restored_deployment_id
FROM release_event_windows failed
JOIN release_event_windows restored ON restored.app_id = failed.app_id
    AND restored.deployment_id = failed.previous_deployment_id AND restored.opened_at = failed.closed_at
JOIN apps a ON a.id = failed.app_id
WHERE failed.app_id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid AND a.status <> 'deleted'
  AND (sqlc.narg(window_id)::uuid IS NULL OR failed.id = sqlc.narg(window_id)::uuid)
  AND (sqlc.narg(deployment_id)::uuid IS NULL OR failed.deployment_id = sqlc.narg(deployment_id)::uuid)
  AND failed.replacement_deployment_id = failed.previous_deployment_id
  AND (restored.checked_project_rollback_id IS NOT NULL OR EXISTS (
      SELECT 1 FROM deployment_rollback_operations op
      WHERE op.app_id = a.id AND op.current_deployment_id = failed.deployment_id
        AND op.target_deployment_id = restored.deployment_id AND op.status = 'complete'
        AND (
            (op.id = failed.id AND op.receipt->>'trigger' IN ('event_loss_watch', 'event_execution_watch'))
            OR (coalesce(op.receipt->>'trigger', 'manual') = 'manual'
                AND (op.receipt->>'created_at')::timestamptz >= failed.opened_at
                AND (op.receipt->>'created_at')::timestamptz < failed.closed_at)
        )
  ))
ORDER BY failed.opened_at DESC, failed.id DESC LIMIT 1;

-- name: ReleaseEventExecutionRecoveryServing :one
SELECT d.id, d.scope
FROM release_event_windows w JOIN deployments d ON d.id = w.deployment_id AND d.app_id = w.app_id
WHERE w.id = sqlc.arg(window_id)::uuid AND w.app_id = sqlc.arg(app_id)::uuid AND w.closed_at IS NULL
  AND d.id = full_production_event_release(w.app_id)
  AND d.rollout_state NOT IN ('pending','rolling_out')
  AND NOT EXISTS (
      SELECT 1 FROM production_event_releases(w.app_id) p WHERE p.deployment_id <> d.id
  )
  AND NOT coalesce((
      -- Match the checkpoint selected by ReadProjectCanaryRouting. An older
      -- needs_operator checkpoint falls through once it loses the active graph.
      SELECT c.status = 'running' OR coalesce(r.id::text, '') = CASE
          WHEN (c.policy->>'percent')::int < 100 THEN c.policy->>'baseline_release_id'
          ELSE c.policy->>'candidate_release_id'
      END
      FROM apps a JOIN project_release_canaries c ON c.project_id = a.project_id AND c.account_id = a.account_id
      LEFT JOIN project_release_sets r ON r.project_id = a.project_id AND r.environment_slug = 'production' AND r.active
      WHERE a.id = w.app_id AND c.status IN ('running', 'needs_operator')
      ORDER BY (c.status = 'running') DESC, c.created_at DESC LIMIT 1
  ), false);

-- name: ReleaseEventExecutionRecoveryCandidates :many
WITH roots AS MATERIALIZED (
    SELECT r.* FROM event_execution_roots r
    WHERE r.release_event_watch_id = sqlc.arg(window_id)::uuid
      AND r.account_id = sqlc.arg(account_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
      AND (r.accepted_at, r.root_invocation_id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_root)::uuid)
      AND (sqlc.narg(root_ids)::uuid[] IS NULL OR r.root_invocation_id = ANY(sqlc.narg(root_ids)::uuid[]))
    ORDER BY r.accepted_at, r.root_invocation_id LIMIT sqlc.arg(page_limit)::integer
)
SELECT r.root_invocation_id, r.accepted_at, r.outbox_id, r.subscription_id,
       coalesce(o.source, '')::text AS event_source, coalesce(o.event_id, '')::text AS event_id,
       coalesce(o.event_type, '')::text AS event_type, coalesce(i.state, '')::text AS failure_code,
       i.completed_at AS failed_at,
       jsonb_build_object('invocation_id', r.root_invocation_id::text, 'state', i.state, 'attempts', i.attempts,
           'generation', i.replay_generation, 'created_at', r.root_created_at, 'completed_at', i.completed_at,
           'dead_letter_id', coalesce(e.id::text, ''))::jsonb AS expected_progress,
       CASE
           WHEN o.id IS NULL OR i.id IS NULL THEN 'evidence_unavailable'
           WHEN i.replay_generation <> 0 OR EXISTS (SELECT 1 FROM invocation_plain_replays p WHERE p.parent_invocation_id = i.id)
                OR EXISTS (SELECT 1 FROM invocation_keyed_replays k WHERE k.parent_invocation_id = i.id)
                OR EXISTS (SELECT 1 FROM event_recovery_items item JOIN event_recovery_jobs j ON j.id = item.job_id
                    WHERE j.release_event_window_id = r.release_event_watch_id
                      AND j.id IS DISTINCT FROM sqlc.narg(ignore_job_id)::uuid
                      AND item.outbox_id = r.outbox_id AND item.subscription_id = r.subscription_id::text)
               THEN 'already_recovered'
           WHEN i.state = 'completed' THEN 'succeeded'
           WHEN i.state NOT IN ('failed', 'dead_letter') OR i.completed_at IS NULL THEN 'unconfirmed'
           WHEN h.invocation_id IS NULL OR i.outcome = 'uncertain' THEN 'unconfirmed'
           WHEN i.source <> 'async_invoke' OR i.environment_id IS NOT NULL OR i.platform_tenant_id IS NOT NULL
                OR i.work_policy_name IS NOT NULL OR i.queue_binding_id IS NOT NULL OR coalesce(i.queue_name, '') <> ''
                OR (i.state = 'dead_letter' AND e.id IS NULL)
                OR EXISTS (SELECT 1 FROM customer_operation_executions op WHERE op.invocation_id = i.id)
               THEN 'unsupported'
           WHEN i.work_expires_at <= sqlc.arg(now_at)::timestamptz OR i.start_deadline_at <= sqlc.arg(now_at)::timestamptz
               THEN 'expired'
           ELSE ''
       END::text AS skip_reason
FROM roots r
LEFT JOIN event_fanout_outbox o ON o.id = r.outbox_id AND o.created_at = r.accepted_at AND o.account_id = r.account_id
LEFT JOIN invocations i ON i.id = r.root_invocation_id AND i.created_at = r.root_created_at
    AND i.app_id = r.app_id AND i.account_id = r.account_id
LEFT JOIN invocation_attempt_history h ON h.invocation_id = i.id AND h.root_created_at = i.created_at
    AND h.root_invocation_id = i.id AND h.replay_generation = 0 AND h.attempt = i.attempts
    AND h.account_id = r.account_id AND h.app_id = r.app_id AND h.answered_by_deployment_id = sqlc.arg(deployment_id)::uuid
    AND h.outcome = i.state AND h.finished_at <= sqlc.arg(rollback_at)::timestamptz
LEFT JOIN production_dead_letter_events e ON e.source = 'invocation' AND e.source_id = i.id
    AND e.account_id = r.account_id AND e.app_id = r.app_id AND e.replayed_at IS NULL
ORDER BY r.accepted_at, r.root_invocation_id;

-- name: CreateReleaseEventExecutionRecovery :one
INSERT INTO event_recovery_jobs(id, account_id, app_id, release_event_window_id, selection, rate_per_second,
                               window_started_at, created_at, updated_at, next_attempt_at, expires_at)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(window_id)::uuid,
        '{"mode":"execution"}'::jsonb, sqlc.arg(rate)::integer, sqlc.arg(now_at)::timestamptz,
        sqlc.arg(now_at)::timestamptz, sqlc.arg(now_at)::timestamptz, sqlc.arg(now_at)::timestamptz, sqlc.arg(expires_at)::timestamptz)
RETURNING id;

-- name: ReleaseEventExecutionRecoveryApproval :one
SELECT j.id FROM event_recovery_jobs j
JOIN release_event_windows w ON w.id = j.release_event_window_id AND w.app_id = j.app_id
WHERE j.id = sqlc.arg(id)::uuid AND j.account_id = sqlc.arg(account_id)::uuid
  AND j.app_id = sqlc.arg(app_id)::uuid AND w.deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: ReleaseEventExecutionRecoveryJobs :many
SELECT j.id FROM release_event_windows w JOIN event_recovery_jobs j ON j.release_event_window_id = w.id AND j.app_id = w.app_id
WHERE w.app_id = sqlc.arg(app_id)::uuid AND w.deployment_id = sqlc.arg(deployment_id)::uuid AND j.account_id = sqlc.arg(account_id)::uuid
ORDER BY j.created_at DESC, j.id DESC LIMIT sqlc.arg(page_limit)::integer;

-- name: GuardReleaseEventExecutionReplay :exec
INSERT INTO release_event_execution_replay_guards(invocation_id, replay_generation, restored_window_id)
VALUES (sqlc.arg(invocation_id)::uuid, sqlc.arg(replay_generation)::bigint, sqlc.arg(window_id)::uuid)
ON CONFLICT (invocation_id) DO UPDATE SET replay_generation = excluded.replay_generation, restored_window_id = excluded.restored_window_id;
