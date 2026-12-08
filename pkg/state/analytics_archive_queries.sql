-- Analytics cold tier (ADR 20261208165344): raw events older than the hot
-- window move to the archive bucket one (environment, UTC day) at a time.

-- name: AnalyticsArchiveCandidates :many
-- (account, environment, UTC day) pairs that still have raw events older
-- than hot_start, for accounts on a plan with a cold tier and no pending
-- deletion, oldest first. Archived days whose rows are not all deleted yet
-- come back too, so the archiver finishes deleting them.
SELECT e.account_id, e.environment_id, (e.at AT TIME ZONE 'UTC')::date AS day
FROM analytics_events e
JOIN accounts a ON a.id = e.account_id
WHERE e.at < sqlc.arg(hot_start)::timestamptz
  AND a.plan::text = ANY(sqlc.arg(plans)::text[])
  AND a.deletion_requested_at IS NULL
GROUP BY 1, 2, 3
ORDER BY 3, 2
LIMIT sqlc.arg(max_rows)::int;

-- name: GetAnalyticsArchiveDay :one
SELECT * FROM analytics_archive_days
WHERE environment_id = sqlc.arg(environment_id)::uuid AND day = sqlc.arg(day)::date;

-- name: ClaimAnalyticsArchiveDay :execrows
-- Claims a day for one archiver: a new claim, or a claim older than
-- stale_before that its holder abandoned. A done day or a live claim is not
-- taken.
INSERT INTO analytics_archive_days (account_id, environment_id, day, object_key, events, bytes, state, claim_id, claimed_at)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(environment_id)::uuid, sqlc.arg(day)::date,
        sqlc.arg(object_key)::text, 0, 0, 'claimed', sqlc.arg(claim_id)::uuid, sqlc.arg(claimed_at)::timestamptz)
ON CONFLICT (environment_id, day) DO UPDATE
SET claim_id = EXCLUDED.claim_id, claimed_at = EXCLUDED.claimed_at
WHERE analytics_archive_days.state = 'claimed'
  AND analytics_archive_days.claimed_at < sqlc.arg(stale_before)::timestamptz;

-- name: CompleteAnalyticsArchiveDay :execrows
-- Marks a claimed day done, if the claim is still the caller's.
UPDATE analytics_archive_days
SET state = 'done', events = sqlc.arg(events)::bigint, bytes = sqlc.arg(bytes)::bigint, archived_at = now()
WHERE environment_id = sqlc.arg(environment_id)::uuid AND day = sqlc.arg(day)::date
  AND state = 'claimed' AND claim_id = sqlc.arg(claim_id)::uuid;

-- name: UpsertAnalyticsDailyForDay :exec
-- Summarizes one environment's raw events of one UTC day per event name.
INSERT INTO analytics_daily (environment_id, account_id, name, day, events, customers, subjects, value_sum)
SELECT e.environment_id, e.account_id, e.name, sqlc.arg(day)::date,
       count(*)::bigint, count(DISTINCT e.customer_id)::bigint,
       count(DISTINCT e.subject_hash)::bigint, COALESCE(sum(e.value), 0)::bigint
FROM analytics_events e
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.at >= sqlc.arg(day_start)::timestamptz AND e.at < sqlc.arg(day_end)::timestamptz
GROUP BY e.environment_id, e.account_id, e.name
ON CONFLICT (environment_id, name, day) DO UPDATE
SET events = EXCLUDED.events, customers = EXCLUDED.customers,
    subjects = EXCLUDED.subjects, value_sum = EXCLUDED.value_sum;

-- name: DeleteAnalyticsEventsOfDay :execrows
-- Deletes up to max_rows raw events of one environment's archived day.
DELETE FROM analytics_events
WHERE id IN (
    SELECT e.id FROM analytics_events e
    WHERE e.environment_id = sqlc.arg(environment_id)::uuid
      AND e.at >= sqlc.arg(day_start)::timestamptz AND e.at < sqlc.arg(day_end)::timestamptz
    LIMIT sqlc.arg(max_rows)::int
);

-- name: ListAnalyticsArchiveDays :many
-- An environment's done archived days in [from_day, until_day), oldest first.
SELECT * FROM analytics_archive_days
WHERE environment_id = sqlc.arg(environment_id)::uuid AND state = 'done'
  AND day >= sqlc.arg(from_day)::date AND day < sqlc.arg(until_day)::date
ORDER BY day;

-- name: AnalyticsDailySeries :many
-- One event's day summaries in [from_day, until_day).
SELECT day, events, customers, subjects, value_sum
FROM analytics_daily
WHERE environment_id = sqlc.arg(environment_id)::uuid AND name = sqlc.arg(name)::text
  AND day >= sqlc.arg(from_day)::date AND day < sqlc.arg(until_day)::date
ORDER BY day;

-- name: ExpiredAnalyticsArchiveDaysForPlan :many
-- Archived or claimed days before cutoff_day of accounts on plan.
SELECT d.* FROM analytics_archive_days d
JOIN accounts a ON a.id = d.account_id
WHERE d.day < sqlc.arg(cutoff_day)::date AND a.plan::text = sqlc.arg(plan)::text
ORDER BY d.day
LIMIT sqlc.arg(max_rows)::int;

-- name: OrphanAnalyticsArchiveDays :many
-- Archived or claimed days of environments that no longer exist or of
-- accounts on a plan without a cold tier.
SELECT d.* FROM analytics_archive_days d
JOIN accounts a ON a.id = d.account_id
WHERE NOT (a.plan::text = ANY(sqlc.arg(plans)::text[]))
   OR NOT EXISTS (SELECT 1 FROM project_environments pe WHERE pe.id = d.environment_id)
ORDER BY d.day
LIMIT sqlc.arg(max_rows)::int;

-- name: DeleteAnalyticsArchiveDay :exec
DELETE FROM analytics_archive_days
WHERE environment_id = sqlc.arg(environment_id)::uuid AND day = sqlc.arg(day)::date;

-- name: DeleteAnalyticsDailyOfDay :exec
DELETE FROM analytics_daily
WHERE environment_id = sqlc.arg(environment_id)::uuid AND day = sqlc.arg(day)::date;
