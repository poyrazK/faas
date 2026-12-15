-- Why a managed PostgreSQL database is awake (gregale postgres activity,
-- ADR-20261125231222). apid is the only writer.

-- name: RecordManagedPostgresComputeStart :one
-- Records one start of the database's compute with its likely cause: the
-- first match of app_wake, cron, request, platform, app_start, running_app
-- over the apps bound to the database at the start, else external. platform
-- is a boot the platform started for a bound app (a snapshot refresh after a
-- node roll, ADR-20261125231222 amendment 1): its detail is the trigger
-- after "platform.". The boot's instance records its start only once ready,
-- after the app has connected, so the boot event is what dates it. A start already
-- recorded is left alone; it reports whether it recorded this one.
WITH db AS (
    SELECT d.id, d.account_id FROM managed_postgres_databases d WHERE d.id = sqlc.arg(database_id)::uuid
), bound AS (
    SELECT DISTINCT b.app_id FROM managed_postgres_bindings b
    WHERE b.database_id = sqlc.arg(database_id)::uuid
      AND b.created_at <= sqlc.arg(started_at)::timestamptz
      AND (b.deleted_at IS NULL OR b.deleted_at > sqlc.arg(started_at)::timestamptz)
), matches AS (
    SELECT 1 AS rank, 'app_wake'::text AS cause, NULL::uuid AS app_id, ''::text AS detail, w.claimed_at AS at
    FROM managed_postgres_app_wake_starts w
    WHERE w.database_id = sqlc.arg(database_id)::uuid
      AND w.claimed_at BETWEEN sqlc.arg(started_at)::timestamptz - interval '30 seconds'
                           AND sqlc.arg(started_at)::timestamptz + interval '5 seconds'
    UNION ALL
    SELECT 2, 'cron', (e.data->>'app_id')::uuid, left(coalesce(e.data->>'path', ''), 512), e.at
    FROM events e
    WHERE e.data ? 'app_id' AND (e.data->>'app_id') IN (SELECT app_id::text FROM bound)
      AND e.kind = 'cron.fired'
      AND e.at BETWEEN sqlc.arg(started_at)::timestamptz - interval '2 minutes'
                   AND sqlc.arg(started_at)::timestamptz + interval '5 seconds'
    UNION ALL
    SELECT 4, 'platform', (e.data->>'app_id')::uuid, left(substr(e.data->>'trigger', length('platform.') + 1), 512), e.at
    FROM events e
    WHERE e.data ? 'app_id' AND (e.data->>'app_id') IN (SELECT app_id::text FROM bound)
      AND e.kind = 'wake.boot_started' AND e.data->>'trigger' LIKE 'platform.%'
      -- A booting app connects within seconds (prod: 0-3 s); a wider window
      -- would let a refresh that never connected hide an outside client.
      AND e.at BETWEEN sqlc.arg(started_at)::timestamptz - interval '30 seconds'
                   AND sqlc.arg(started_at)::timestamptz + interval '5 seconds'
    UNION ALL
    SELECT CASE WHEN coalesce(e.data->>'request_id', '') <> '' THEN 3 ELSE 5 END,
           CASE WHEN coalesce(e.data->>'request_id', '') <> '' THEN 'request' ELSE 'app_start' END,
           (e.data->>'app_id')::uuid, '', e.at
    FROM events e
    WHERE e.data ? 'app_id' AND (e.data->>'app_id') IN (SELECT app_id::text FROM bound)
      AND e.kind = 'wake.admitted'
      AND e.at BETWEEN sqlc.arg(started_at)::timestamptz - interval '1 minute'
                   AND sqlc.arg(started_at)::timestamptz + interval '5 seconds'
    UNION ALL
    SELECT 6, 'running_app', i.app_id, '', i.started_at
    FROM instances i
    WHERE i.app_id IN (SELECT app_id FROM bound) AND i.kind = 'wake'
      AND i.started_at <= sqlc.arg(started_at)::timestamptz
      AND (i.terminal_at IS NULL OR i.terminal_at >= sqlc.arg(started_at)::timestamptz)
      AND NOT (i.state IN ('pending', 'parked', 'frozen') AND coalesce(i.parked_at, i.started_at) <= sqlc.arg(started_at)::timestamptz)
    UNION ALL
    SELECT 7, 'external', NULL::uuid, '', NULL::timestamptz
), best AS (
    SELECT cause, app_id, detail FROM matches ORDER BY rank, at DESC NULLS LAST LIMIT 1
)
INSERT INTO managed_postgres_compute_starts
    (database_id, account_id, provider_operation_id, started_at, cause, cause_app_id, cause_detail)
SELECT db.id, db.account_id, sqlc.arg(provider_operation_id)::text, sqlc.arg(started_at)::timestamptz,
       best.cause, best.app_id, best.detail
FROM db CROSS JOIN best
ON CONFLICT (database_id, provider_operation_id) DO NOTHING
RETURNING true AS recorded;

-- name: RecordManagedPostgresComputeSuspend :execrows
-- Closes the database's latest start at or before the suspend, if it is
-- still open.
UPDATE managed_postgres_compute_starts s SET suspended_at = sqlc.arg(suspended_at)::timestamptz
WHERE s.database_id = sqlc.arg(database_id)::uuid AND s.suspended_at IS NULL
  AND s.started_at = (
      SELECT max(o.started_at) FROM managed_postgres_compute_starts o
      WHERE o.database_id = sqlc.arg(database_id)::uuid AND o.started_at <= sqlc.arg(suspended_at)::timestamptz);

-- A start's end is its suspend; one whose suspend was never read ends at
-- the database's next recorded start (a compute runs once at a time), and
-- only the latest open start runs to now.

-- name: PruneManagedPostgresComputeStarts :execrows
-- Deletes up to batch_size starts recorded before the cutoff.
DELETE FROM managed_postgres_compute_starts s
WHERE (s.database_id, s.provider_operation_id) IN (
    SELECT o.database_id, o.provider_operation_id FROM managed_postgres_compute_starts o
    WHERE o.started_at < sqlc.arg(cutoff)::timestamptz
    LIMIT sqlc.arg(batch_size)::int);

-- name: PruneManagedPostgresAppWakeStarts :execrows
-- Deletes up to batch_size wake-with-app claims made before the cutoff.
DELETE FROM managed_postgres_app_wake_starts w
WHERE (w.database_id, w.claimed_at) IN (
    SELECT o.database_id, o.claimed_at FROM managed_postgres_app_wake_starts o
    WHERE o.claimed_at < sqlc.arg(cutoff)::timestamptz
    LIMIT sqlc.arg(batch_size)::int);

-- name: ListManagedPostgresComputeStarts :many
-- The database's starts awake at or after since, newest first.
SELECT s.provider_operation_id, s.started_at, s.suspended_at, s.cause, s.cause_app_id, s.cause_detail,
       coalesce(a.slug, '')::text AS cause_app_slug
FROM managed_postgres_compute_starts s
LEFT JOIN apps a ON a.id = s.cause_app_id
WHERE s.database_id = sqlc.arg(database_id)::uuid
  AND coalesce(s.suspended_at, (SELECT min(n.started_at) FROM managed_postgres_compute_starts n WHERE n.database_id = s.database_id AND n.started_at > s.started_at), 'infinity'::timestamptz) > sqlc.arg(since)::timestamptz
ORDER BY s.started_at DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ManagedPostgresComputeStartCauses :many
-- The database's starts awake in [since, now] grouped by cause, with the
-- awake seconds inside it, most starts first.
WITH spans AS (
    SELECT s.cause, s.cause_app_id, s.cause_detail, s.started_at,
           least(coalesce(s.suspended_at, (SELECT min(n.started_at) FROM managed_postgres_compute_starts n WHERE n.database_id = s.database_id AND n.started_at > s.started_at), sqlc.arg(now)::timestamptz), sqlc.arg(now)::timestamptz) AS ended_at
    FROM managed_postgres_compute_starts s
    WHERE s.database_id = sqlc.arg(database_id)::uuid AND s.started_at < sqlc.arg(now)::timestamptz
)
SELECT p.cause, p.cause_app_id, p.cause_detail, coalesce(a.slug, '')::text AS cause_app_slug,
       count(*)::int AS starts,
       coalesce(sum(extract(epoch FROM (p.ended_at - greatest(p.started_at, sqlc.arg(since)::timestamptz)))), 0)::bigint AS awake_seconds,
       min(p.started_at)::timestamptz AS first_started_at
FROM spans p
LEFT JOIN apps a ON a.id = p.cause_app_id
WHERE p.ended_at > sqlc.arg(since)::timestamptz
GROUP BY p.cause, p.cause_app_id, p.cause_detail, a.slug
ORDER BY starts DESC, awake_seconds DESC;

-- name: ManagedPostgresAccountComputeStarts :many
-- Each of the account's databases' starts awake in [since, now] and their
-- awake seconds inside it.
WITH spans AS (
    SELECT s.database_id, s.started_at,
           least(coalesce(s.suspended_at, (SELECT min(n.started_at) FROM managed_postgres_compute_starts n WHERE n.database_id = s.database_id AND n.started_at > s.started_at), sqlc.arg(now)::timestamptz), sqlc.arg(now)::timestamptz) AS ended_at
    FROM managed_postgres_compute_starts s
    WHERE s.account_id = sqlc.arg(account_id)::uuid AND s.started_at < sqlc.arg(now)::timestamptz
)
SELECT p.database_id, count(*)::int AS starts,
       coalesce(sum(extract(epoch FROM (p.ended_at - greatest(p.started_at, sqlc.arg(since)::timestamptz)))), 0)::bigint AS awake_seconds
FROM spans p
WHERE p.ended_at > sqlc.arg(since)::timestamptz
GROUP BY p.database_id;

-- name: ManagedPostgresDatabaseComputeUnitSeconds :many
-- Each of the account's databases' compute unit seconds in usage windows
-- starting at or after since.
SELECT u.database_id, coalesce(sum(u.quantity), 0)::bigint AS compute_unit_seconds
FROM managed_postgres_usage u
WHERE u.account_id = sqlc.arg(account_id)::uuid AND u.meter = 'compute_unit_seconds'
  AND u.window_from >= sqlc.arg(since)::timestamptz
GROUP BY u.database_id;

-- name: RecordManagedPostgresAwakeNotices :execrows
-- Records the week's notices (ADR-20261125231222): each ready scale-to-zero
-- database awake at least min_awake_seconds over [week_start, week_start+7d)
-- whose most frequent cause holds at least min_cause_percent of its starts.
-- A database already noticed for the week is left alone. A start ends at
-- its suspend or else the database's next start; one with neither (its
-- suspend not read yet) counts no awake time, so a notice never claims time
-- it cannot show.
WITH week AS (
    -- UTC weeks, whatever the session's time zone.
    SELECT sqlc.arg(week_start)::date::timestamp AT TIME ZONE 'UTC' AS lo, (sqlc.arg(week_start)::date + 7)::timestamp AT TIME ZONE 'UTC' AS hi
), spans AS (
    SELECT s.database_id, s.account_id, s.cause, s.cause_app_id, s.cause_detail, s.started_at,
           coalesce(s.suspended_at,
                    (SELECT min(n.started_at) FROM managed_postgres_compute_starts n
                     WHERE n.database_id = s.database_id AND n.started_at > s.started_at),
                    s.started_at) AS ended_at
    FROM managed_postgres_compute_starts s CROSS JOIN week
    WHERE s.started_at < week.hi
), starts AS (
    SELECT p.database_id, p.account_id, p.cause, p.cause_app_id, p.cause_detail,
           extract(epoch FROM least(p.ended_at, week.hi) - greatest(p.started_at, week.lo))::bigint AS awake
    FROM spans p CROSS JOIN week
    WHERE p.started_at >= week.lo OR p.ended_at > week.lo
), totals AS (
    SELECT database_id, min(account_id::text)::uuid AS account_id, count(*)::int AS starts, sum(greatest(awake, 0))::bigint AS awake_seconds
    FROM starts GROUP BY database_id
), causes AS (
    -- Requests are the app's real traffic, and platform boots are Gregale's:
    -- the account has nothing to change, so neither can be the noticed cause
    -- (dropped before the pick, so a tie cannot hide a cause it can change).
    SELECT DISTINCT ON (database_id) database_id, cause, cause_app_id, cause_detail, count(*)::int AS cause_starts
    FROM starts WHERE cause NOT IN ('request', 'platform')
    GROUP BY database_id, cause, cause_app_id, cause_detail
    ORDER BY database_id, count(*) DESC, cause
)
INSERT INTO managed_postgres_awake_notices
    (database_id, account_id, week_start, awake_seconds, starts, cause, cause_app_id, cause_detail, cause_starts)
SELECT t.database_id, t.account_id, sqlc.arg(week_start)::date, t.awake_seconds, t.starts, c.cause, c.cause_app_id, c.cause_detail, c.cause_starts
FROM totals t JOIN causes c ON c.database_id = t.database_id
JOIN managed_postgres_databases d ON d.id = t.database_id
WHERE d.state = 'ready' AND d.scale_to_zero AND d.deleted_at IS NULL
  AND t.awake_seconds >= sqlc.arg(min_awake_seconds)::bigint
  AND c.cause_starts * 100 >= t.starts * sqlc.arg(min_cause_percent)::int
ON CONFLICT (database_id, week_start) DO NOTHING;

-- name: ListUnmailedManagedPostgresAwakeNotices :many
-- Notices recorded at or after since that no email has claimed, oldest first.
SELECT n.database_id, n.account_id, n.week_start, n.awake_seconds, n.starts, n.cause, n.cause_detail, n.cause_starts, n.recorded_at,
       d.name, coalesce(a.slug, '')::text AS cause_app_slug
FROM managed_postgres_awake_notices n
JOIN managed_postgres_databases d ON d.id = n.database_id
LEFT JOIN apps a ON a.id = n.cause_app_id
WHERE n.mailed_at IS NULL AND n.recorded_at >= sqlc.arg(since)::timestamptz
  -- An app cause whose app is gone cannot be named: it is not mailed.
  AND (n.cause IN ('app_wake', 'external') OR a.slug IS NOT NULL)
ORDER BY n.recorded_at, n.database_id
LIMIT sqlc.arg(row_limit)::int;

-- name: ClaimManagedPostgresAwakeNoticeMail :execrows
-- Claims one unmailed notice for a direct send (ADR-20261125231222
-- amendment 2026-12-10); zero rows when it was already mailed.
UPDATE managed_postgres_awake_notices SET mailed_at = sqlc.arg(mailed_at)::timestamptz
WHERE database_id = sqlc.arg(database_id)::uuid AND week_start = sqlc.arg(week_start)::date AND mailed_at IS NULL;

-- name: ReleaseManagedPostgresAwakeNoticeMail :execrows
-- Gives a claim back after its send failed, so the next pass retries it.
UPDATE managed_postgres_awake_notices SET mailed_at = NULL
WHERE database_id = sqlc.arg(database_id)::uuid AND week_start = sqlc.arg(week_start)::date
  AND mailed_at = sqlc.arg(mailed_at)::timestamptz;
