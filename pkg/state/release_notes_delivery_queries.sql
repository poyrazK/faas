-- Release notes delivery (ADR-20261229180000).

-- name: SetReleaseNotesDelivery :one
-- Changing the channels keeps enabled_at, so nothing is skipped or repeated.
INSERT INTO app_release_notes_delivery (app_id, account_id, channel_ids, updated_by, enabled_at, updated_at)
VALUES (sqlc.arg(app_id), sqlc.arg(account_id), sqlc.arg(channel_ids)::uuid[], sqlc.arg(updated_by), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (app_id) DO UPDATE SET channel_ids = EXCLUDED.channel_ids, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: GetReleaseNotesDelivery :one
SELECT * FROM app_release_notes_delivery WHERE app_id = sqlc.arg(app_id);

-- name: DeleteReleaseNotesDelivery :execrows
DELETE FROM app_release_notes_delivery WHERE app_id = sqlc.arg(app_id);

-- name: CountReleaseNotesWebhooks :one
SELECT count(*) FROM app_webhooks h
JOIN apps a ON a.id = sqlc.arg(app_id) AND a.account_id = h.account_id
WHERE h.enabled AND 'release.notes.ready' = ANY(h.event_filter)
  AND ((h.scope = 'app' AND h.app_id = a.id)
       OR (h.scope = 'account' AND h.app_id IS NULL AND account_may_see_org_resources(h.account_id, a.org_id)));

-- name: LatestReleaseNotesSend :one
-- The app's newest announced release and how its channels took it.
SELECT s.deployment_id, d.revision, s.state, s.finished_at,
       COALESCE(e.state, '')::text AS channel_state, COALESCE(e.last_error, '')::text AS channel_error
FROM release_notes_sends s
JOIN deployments d ON d.id = s.deployment_id
LEFT JOIN release_approval_events e ON e.deployment_id = s.deployment_id AND e.event = 'release_notes'
WHERE s.app_id = sqlc.arg(app_id)
ORDER BY s.created_at DESC, d.revision DESC
LIMIT 1;

-- name: RecordReleaseNotesSends :execrows
-- A release is announced once it took over production: a rollout that
-- completed and got all traffic, or an activated project release that is not a
-- rollback. One that a newer release replaced since is announced too; its
-- commits are in no other notes. A canary takes over when it completes and a
-- manual split when it reaches 100%, however long after their first traffic. A
-- rollback also sets promoted_at, but a newer release has served by then.
INSERT INTO release_notes_sends (deployment_id, app_id, next_attempt_at, created_at)
SELECT d.id, d.app_id, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
FROM app_release_notes_delivery c
JOIN apps a ON a.id = c.app_id AND a.status <> 'deleted' AND COALESCE(a.preview_of_slug, '') = ''
JOIN deployments d ON d.app_id = a.id AND d.scope IN ('', 'default', 'production') AND d.deleted_at IS NULL
WHERE NOT EXISTS (SELECT 1 FROM release_notes_sends s WHERE s.deployment_id = d.id)
  AND ((d.rollout_state = 'complete' AND d.status IN ('live', 'superseded') AND EXISTS (
            SELECT 1 FROM deployment_first_traffic f WHERE f.deployment_id = d.id
              AND (d.canary_total_steps > 0 OR d.traffic_percent = 100 OR f.entered_at_full_traffic OR d.promoted_at IS NOT NULL)
              AND (f.recorded_at >= GREATEST(c.enabled_at, sqlc.arg(since)::timestamptz)
                   OR (d.canary_total_steps > 0 AND d.rollout_completed_at >= GREATEST(c.enabled_at, sqlc.arg(since)::timestamptz))
                   OR (d.promoted_at >= GREATEST(c.enabled_at, sqlc.arg(since)::timestamptz) AND NOT EXISTS (
                        SELECT 1 FROM deployments n JOIN deployment_first_traffic nf ON nf.deployment_id = n.id
                        WHERE n.app_id = d.app_id AND n.scope IN ('', 'default', 'production') AND n.created_at > d.created_at)))))
       OR EXISTS (
            SELECT 1 FROM project_release_activation_receipts p
            LEFT JOIN project_release_sets r ON r.id = p.release_id
            WHERE p.deployment_id = d.id AND p.environment = 'production' AND r.rollback_source_release_id IS NULL
              AND p.recorded_at >= GREATEST(c.enabled_at, sqlc.arg(since)::timestamptz)))
ORDER BY d.created_at
LIMIT sqlc.arg(max_rows)::integer
ON CONFLICT (deployment_id) DO NOTHING;

-- name: ClaimReleaseNotesSends :many
-- Moving next_attempt_at forward is the lease; attempts tells a late worker
-- that another one took over.
UPDATE release_notes_sends s
SET attempts = s.attempts + 1, next_attempt_at = sqlc.arg(leased_until)::timestamptz
WHERE s.deployment_id IN (
    SELECT due.deployment_id FROM release_notes_sends due
    WHERE due.state = 'pending' AND due.next_attempt_at <= sqlc.arg(now)::timestamptz
    ORDER BY due.next_attempt_at, due.deployment_id
    LIMIT sqlc.arg(max_rows)::integer
    FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: RetryReleaseNotesSend :execrows
UPDATE release_notes_sends SET next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id) AND state = 'pending' AND attempts = sqlc.arg(attempts);

-- name: SkipReleaseNotesSend :execrows
UPDATE release_notes_sends SET state = 'skipped', finished_at = sqlc.arg(now)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id) AND state = 'pending' AND attempts = sqlc.arg(attempts);

-- name: FinishReleaseNotesSend :one
-- One statement, so a release's notes are queued once for every destination
-- or not at all. A setting turned off meanwhile queues nothing.
WITH done AS (
    UPDATE release_notes_sends s SET state = 'sent', finished_at = sqlc.arg(now)::timestamptz
    WHERE s.deployment_id = sqlc.arg(deployment_id) AND s.state = 'pending' AND s.attempts = sqlc.arg(attempts)
    RETURNING s.deployment_id, s.app_id
), target AS (
    SELECT done.deployment_id, done.app_id, a.account_id, a.org_id, c.channel_ids
    FROM done JOIN apps a ON a.id = done.app_id JOIN app_release_notes_delivery c ON c.app_id = done.app_id
), notices AS (
    INSERT INTO release_approval_events (id, account_id, app_id, deployment_id, event, channel_ids, payload, next_attempt_at, created_at)
    SELECT gen_random_uuid(), target.account_id, target.app_id, target.deployment_id, 'release_notes', target.channel_ids,
           sqlc.arg(notice)::jsonb, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
    FROM target WHERE cardinality(target.channel_ids) > 0
    ON CONFLICT (deployment_id, event) DO NOTHING
    RETURNING id
), hooks AS (
    INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload)
    SELECT h.id, target.app_id, h.account_id, 'release.notes.ready', sqlc.arg(webhook)::jsonb
    FROM target JOIN app_webhooks h ON h.account_id = target.account_id
    WHERE h.enabled AND 'release.notes.ready' = ANY(h.event_filter)
      AND ((h.scope = 'app' AND h.app_id = target.app_id)
           OR (h.scope = 'account' AND h.app_id IS NULL AND account_may_see_org_resources(h.account_id, target.org_id)))
    RETURNING id
)
SELECT (SELECT count(*) FROM done)::bigint AS finished, (SELECT count(*) FROM notices)::bigint AS notices, (SELECT count(*) FROM hooks)::bigint AS webhooks;
