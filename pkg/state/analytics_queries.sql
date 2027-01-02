-- Product analytics (ADR 20261117084505).

-- name: AnalyticsEventCatalog :many
-- One backward index lookup per registered name. Request events bypass name registration.
SELECT names.name, recent.at AS last_seen
FROM (
    SELECT name FROM flag_event_names WHERE environment_id = sqlc.arg(environment_id)::uuid
    UNION SELECT 'gregale.request'::text AS name
) names
CROSS JOIN LATERAL (
    SELECT e.at FROM analytics_events e
    WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = names.name
      AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
    ORDER BY e.at DESC
    LIMIT 1
) recent
ORDER BY recent.at DESC, names.name;

-- name: AnalyticsPropertyKeysKnown :many
SELECT key FROM analytics_property_keys
WHERE environment_id = sqlc.arg(environment_id)::uuid AND key = ANY(sqlc.arg(keys)::text[]);

-- name: AddAnalyticsPropertyKey :execrows
-- Registers a property key while the environment holds fewer than max_keys.
INSERT INTO analytics_property_keys (environment_id, key)
SELECT sqlc.arg(environment_id)::uuid, sqlc.arg(key)::text
WHERE (SELECT count(*) FROM analytics_property_keys k WHERE k.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_keys)::bigint
ON CONFLICT (environment_id, key) DO NOTHING;

-- name: AnalyticsEventSeries :many
-- Events, units and value per time bucket and breakdown value. by_kind is
-- property, flag, profile or empty; a series breaks down by the event's own
-- value, or by the current profile of the event's user (subject units only,
-- ADR-20261220100138 §4). profile_filter keeps events of users whose
-- profile holds every given value. An anonymous visitor's event has no
-- customer and counts only in subject series (§3). by_depth groups the values
-- by their first by_depth path segments, as AnalyticsValueGroup does.
SELECT date_bin(make_interval(secs => sqlc.arg(bucket_seconds)::float8), e.at, sqlc.arg(origin)::timestamptz)::timestamptz AS bucket_start,
       (CASE WHEN sqlc.arg(by_depth)::int = 0 THEN b.value
            WHEN cardinality(b.segments) > sqlc.arg(by_depth)::int
                THEN CASE WHEN b.value LIKE '/%' THEN '/' ELSE '' END
                     || array_to_string(b.segments[1:sqlc.arg(by_depth)::int], '/') || '/*'
            WHEN b.value <> '' AND btrim(b.value, '/') = '' THEN '/'
            ELSE rtrim(b.value, '/') END)::text AS breakdown,
       count(*)::bigint AS events,
       count(DISTINCT CASE WHEN sqlc.arg(unit)::text = 'subject' THEN encode(COALESCE(l.subject_hash, e.subject_hash), 'hex') ELSE e.customer_id::text END)::bigint AS units,
       COALESCE(sum(e.value), 0)::bigint AS value_sum
FROM analytics_events e
LEFT JOIN analytics_subject_links l ON sqlc.arg(unit)::text = 'subject'
     AND l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
LEFT JOIN analytics_subject_profiles sp ON sqlc.arg(unit)::text = 'subject'
     AND (sqlc.arg(by_kind)::text = 'profile' OR sqlc.arg(profile_filter)::jsonb <> '{}'::jsonb)
     AND sp.environment_id = e.environment_id AND sp.subject_hash = COALESCE(l.subject_hash, e.subject_hash)
CROSS JOIN LATERAL (SELECT k.value, string_to_array(btrim(k.value, '/'), '/') AS segments FROM (SELECT
       (CASE sqlc.arg(by_kind)::text
            WHEN 'property' THEN COALESCE(e.properties->>sqlc.arg(by_key)::text, '(none)')
            WHEN 'flag' THEN COALESCE(e.flags->>sqlc.arg(by_key)::text, '(none)')
            WHEN 'profile' THEN COALESCE(sp.properties->>sqlc.arg(by_key)::text, '(none)')
            ELSE '' END)::text AS value) k) b
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR sp.properties @> sqlc.arg(profile_filter)::jsonb)
  AND CASE WHEN sqlc.arg(unit)::text = 'subject' THEN e.subject_hash IS NOT NULL ELSE e.customer_id IS NOT NULL END
  AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM analytics_cohort_members m
      WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
  ))
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: CompareAnalyticsTrendCohorts :many
-- Read both cohorts and their events in one statement. Overlapping members
-- contribute independently to each cohort's series.
SELECT m.cohort_id,
       date_bin(make_interval(secs => sqlc.arg(bucket_seconds)::float8), e.at, sqlc.arg(origin)::timestamptz)::timestamptz AS bucket_start,
       count(*)::bigint AS events,
       count(DISTINCT e.customer_id)::bigint AS units,
       COALESCE(sum(e.value), 0)::bigint AS value_sum
FROM analytics_events e
JOIN analytics_cohort_members m ON m.customer_id = e.customer_id
  AND m.cohort_id IN (sqlc.arg(primary_id)::uuid, sqlc.arg(comparison_id)::uuid)
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: CompareAnalyticsTrendEvents :many
-- A shared scan aligns both event counts and their distinct accounts.
-- Anonymous visitors' events have no account and are left out.
SELECT e.name,
       date_bin(make_interval(secs => sqlc.arg(bucket_seconds)::float8), e.at, sqlc.arg(origin)::timestamptz)::timestamptz AS bucket_start,
       count(*)::bigint AS events,
       count(DISTINCT e.customer_id)::bigint AS units,
       COALESCE(sum(e.value), 0)::bigint AS value_sum
FROM analytics_events e
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.name IN (sqlc.arg(name)::text, sqlc.arg(comparison_event)::text)
  AND e.customer_id IS NOT NULL
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM analytics_cohort_members m
      WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
  ))
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: AnalyticsEventPropertyKeys :many
SELECT DISTINCT jsonb_object_keys(e.properties)::text AS property_key
FROM analytics_events e
LEFT JOIN analytics_subject_links l ON sqlc.arg(unit)::text = 'subject'
     AND l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
LEFT JOIN analytics_subject_profiles sp ON sqlc.arg(unit)::text = 'subject' AND sqlc.arg(profile_filter)::jsonb <> '{}'::jsonb
     AND sp.environment_id = e.environment_id AND sp.subject_hash = COALESCE(l.subject_hash, e.subject_hash)
WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR sp.properties @> sqlc.arg(profile_filter)::jsonb)
  AND CASE WHEN sqlc.arg(unit)::text = 'subject' THEN e.subject_hash IS NOT NULL ELSE e.customer_id IS NOT NULL END
  AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM analytics_cohort_members m
      WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
  ))
ORDER BY 1;

-- name: AnalyticsEventPropertySeries :many
-- Keep selected values first, then the most frequent values. Count all units
-- per bucket independently, including events with missing values.
WITH popular AS (
    SELECT counts.property_value
    FROM (
        SELECT e.properties->>sqlc.arg(property_key)::text AS property_value, count(*) AS events
        FROM analytics_events e
        LEFT JOIN analytics_subject_links l ON sqlc.arg(unit)::text = 'subject'
             AND l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
        LEFT JOIN analytics_subject_profiles sp ON sqlc.arg(unit)::text = 'subject' AND sqlc.arg(profile_filter)::jsonb <> '{}'::jsonb
             AND sp.environment_id = e.environment_id AND sp.subject_hash = COALESCE(l.subject_hash, e.subject_hash)
        WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(name)::text
          AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
          AND e.properties @> sqlc.arg(filter)::jsonb AND e.properties ? sqlc.arg(property_key)::text
          AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR sp.properties @> sqlc.arg(profile_filter)::jsonb)
          AND CASE WHEN sqlc.arg(unit)::text = 'subject' THEN e.subject_hash IS NOT NULL ELSE e.customer_id IS NOT NULL END
          AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
              SELECT 1 FROM analytics_cohort_members m
              WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
          ))
        GROUP BY 1
    ) counts
    ORDER BY COALESCE(counts.property_value = ANY(sqlc.arg(selected_values)::text[]), false) DESC,
             counts.events DESC, counts.property_value COLLATE "C"
    LIMIT sqlc.arg(max_values)::int
)
SELECT date_bin(make_interval(secs => sqlc.arg(bucket_seconds)::float8), e.at, sqlc.arg(origin)::timestamptz)::timestamptz AS bucket_start,
       (GROUPING(p.property_value) = 1)::boolean AS overall,
       COALESCE(p.property_value, '')::text AS property_value,
       count(*)::bigint AS events,
       count(DISTINCT CASE WHEN sqlc.arg(unit)::text = 'subject' THEN encode(COALESCE(l.subject_hash, e.subject_hash), 'hex') ELSE e.customer_id::text END)::bigint AS units,
       COALESCE(sum(e.value), 0)::bigint AS value_sum
FROM analytics_events e
LEFT JOIN popular p ON p.property_value = e.properties->>sqlc.arg(property_key)::text
LEFT JOIN analytics_subject_links l ON sqlc.arg(unit)::text = 'subject'
     AND l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
LEFT JOIN analytics_subject_profiles sp ON sqlc.arg(unit)::text = 'subject' AND sqlc.arg(profile_filter)::jsonb <> '{}'::jsonb
     AND sp.environment_id = e.environment_id AND sp.subject_hash = COALESCE(l.subject_hash, e.subject_hash)
WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR sp.properties @> sqlc.arg(profile_filter)::jsonb)
  AND CASE WHEN sqlc.arg(unit)::text = 'subject' THEN e.subject_hash IS NOT NULL ELSE e.customer_id IS NOT NULL END
  AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM analytics_cohort_members m
      WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
  ))
GROUP BY GROUPING SETS ((1), (1, p.property_value))
HAVING GROUPING(p.property_value) = 1 OR p.property_value IS NOT NULL
ORDER BY 1, 2 DESC, 3;

-- name: AnalyticsEntriesByCustomer :many
-- Each customer's first matching event in the range. exclude_browser is for
-- cohorts, which browser events never feed (ADR-20261205221000 §1).
SELECT DISTINCT ON (e.customer_id) e.customer_id, e.at, e.properties, e.flags
FROM analytics_events e
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.customer_id IS NOT NULL
  AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (NOT sqlc.arg(exclude_browser)::bool OR e.source <> 'browser')
ORDER BY e.customer_id, e.at
LIMIT sqlc.arg(max_rows)::int;

-- name: AnalyticsEntriesFromLiveCohorts :many
-- Read both sides from one snapshot. The row limit applies independently to each cohort.
SELECT cohort.id AS cohort_id, entry.customer_id, entry.at
FROM analytics_cohorts cohort
CROSS JOIN LATERAL (
    SELECT DISTINCT ON (e.customer_id) e.customer_id, e.at
    FROM analytics_events e
    JOIN analytics_cohort_members member ON member.cohort_id = cohort.id AND member.customer_id = e.customer_id
    WHERE e.environment_id = cohort.environment_id AND e.name = sqlc.arg(name)::text
      AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
      AND e.properties @> sqlc.arg(filter)::jsonb
    ORDER BY e.customer_id, e.at
    LIMIT sqlc.arg(max_rows)::int
) AS entry
WHERE cohort.environment_id = sqlc.arg(environment_id)::uuid AND cohort.id = ANY(sqlc.arg(cohort_ids)::uuid[])
ORDER BY cohort.id, entry.customer_id;

-- name: AnalyticsAccountActivityPage :many
-- Keep the full timestamp and ID in the cursor so events at the same instant paginate in order.
SELECT e.id, e.name, e.at, e.properties
FROM analytics_events e
WHERE e.account_id = sqlc.arg(account_id)::uuid
  AND e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.customer_id = sqlc.arg(customer_id)::uuid
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND (sqlc.arg(event_name)::text = '' OR e.name = sqlc.arg(event_name)::text)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (e.at, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_id)::bigint))
ORDER BY e.at DESC, e.id DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: AnalyticsEventAccountsPage :many
-- Count accounts and events before applying the cursor. The totals row
-- survives an empty page so a cursor never changes the reported totals.
WITH grouped AS (
    SELECT e.customer_id, count(*)::bigint AS events,
           min(e.at)::timestamptz AS first_at, max(e.at)::timestamptz AS last_at
    FROM analytics_events e
    WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(name)::text
      AND e.customer_id IS NOT NULL
      AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
      AND e.properties @> sqlc.arg(filter)::jsonb
      AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
          SELECT 1 FROM analytics_cohort_members m
          WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
      ))
    GROUP BY e.customer_id
), page AS (
    SELECT g.* FROM grouped g
    WHERE sqlc.narg(after_id)::uuid IS NULL OR g.customer_id > sqlc.narg(after_id)::uuid
    ORDER BY g.customer_id
    LIMIT sqlc.arg(max_rows)::int
), totals AS (
    SELECT count(*)::bigint AS total_accounts, COALESCE(sum(g.events), 0)::bigint AS total_events
    FROM grouped g
)
SELECT p.customer_id, COALESCE(p.events, 0)::bigint AS events, p.first_at, p.last_at,
       t.total_accounts, t.total_events
FROM totals t
LEFT JOIN page p ON true
ORDER BY p.customer_id;

-- name: AnalyticsEventAccountCount :one
-- Distinct accounts that sent the event in the range. With property_key, only
-- events whose value for it is one of property_values count, as in a property
-- series.
SELECT count(DISTINCT e.customer_id)::bigint
FROM analytics_events e
WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.narg(property_key)::text IS NULL OR (
      e.properties ? sqlc.narg(property_key)::text
      AND e.properties->>sqlc.narg(property_key)::text = ANY(sqlc.arg(property_values)::text[])
  ))
  AND (sqlc.narg(cohort_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM analytics_cohort_members m
      WHERE m.cohort_id = sqlc.narg(cohort_id)::uuid AND m.customer_id = e.customer_id
  ));

-- name: AnalyticsEntriesBySubject :many
-- Each subject's first matching event in the range. With resolve, an
-- anonymous identifier's events belong to the user it links to
-- (ADR-20261220100138 §2), and the user's current profile comes back with
-- the entry; profile_filter keeps users whose profile holds every given
-- value (§4). Without resolve (experiments) browser events are left out.
SELECT DISTINCT ON (COALESCE(l.subject_hash, e.subject_hash)) COALESCE(l.subject_hash, e.subject_hash)::bytea AS subject_hash,
       e.at, e.properties, e.flags, COALESCE(sp.properties, '{}'::jsonb)::jsonb AS profile
FROM analytics_events e
LEFT JOIN analytics_subject_links l ON sqlc.arg(resolve)::bool
     AND l.environment_id = e.environment_id AND l.anonymous_hash = e.subject_hash
LEFT JOIN analytics_subject_profiles sp ON sqlc.arg(resolve)::bool
     AND sp.environment_id = e.environment_id AND sp.subject_hash = COALESCE(l.subject_hash, e.subject_hash)
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.subject_hash IS NOT NULL
  AND (sqlc.arg(resolve)::bool OR e.source <> 'browser')
  AND e.name = sqlc.arg(name)::text
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR sp.properties @> sqlc.arg(profile_filter)::jsonb)
ORDER BY COALESCE(l.subject_hash, e.subject_hash), e.at
LIMIT sqlc.arg(max_rows)::int;

-- name: AnalyticsEntriesFromSavedCohort :many
-- A NULL entry distinguishes an existing cohort with no matches from a
-- missing or out-of-scope cohort, which returns no rows.
SELECT entry.customer_id, entry.at, entry.properties, entry.flags
FROM saved_account_cohorts c
LEFT JOIN LATERAL (
    SELECT m.customer_id, first_event.at, first_event.properties, first_event.flags
    FROM saved_account_cohort_members m
    CROSS JOIN LATERAL (
        SELECT e.at, e.properties, e.flags
        FROM analytics_events e
        WHERE e.environment_id = c.environment_id AND e.customer_id = m.customer_id
          AND e.name = sqlc.arg(name)::text
          AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
          AND e.properties @> sqlc.arg(filter)::jsonb
        ORDER BY e.at, e.id
        LIMIT 1
    ) first_event
    WHERE m.cohort_id = c.id
    ORDER BY m.customer_id
    LIMIT sqlc.arg(max_rows)::int
) entry ON true
WHERE c.environment_id = sqlc.arg(environment_id)::uuid AND c.id = sqlc.arg(cohort_id)::uuid
ORDER BY entry.customer_id;

-- name: LockSavedAccountCohortCreation :exec
SELECT pg_advisory_xact_lock(hashtextextended('saved-account-cohorts:' || sqlc.arg(environment_id)::uuid::text, 0));

-- name: CreateSavedAccountCohort :one
INSERT INTO saved_account_cohorts (environment_id, name, source, captured_at, accounts)
SELECT sqlc.arg(environment_id)::uuid, sqlc.arg(name)::text, sqlc.arg(source)::jsonb,
       sqlc.arg(captured_at)::timestamptz, sqlc.arg(accounts)::int
WHERE (SELECT count(*) FROM saved_account_cohorts c WHERE c.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_cohorts)::bigint
RETURNING *;

-- name: InsertSavedAccountCohortMembers :execrows
INSERT INTO saved_account_cohort_members (cohort_id, customer_id)
SELECT sqlc.arg(cohort_id)::uuid, t.id
FROM platform_tenants t
WHERE t.account_id = sqlc.arg(account_id)::uuid AND t.id = ANY(sqlc.arg(customer_ids)::uuid[]);

-- name: ListSavedAccountCohorts :many
SELECT * FROM saved_account_cohorts
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY captured_at DESC, id DESC;

-- name: GetSavedAccountCohort :one
SELECT * FROM saved_account_cohorts WHERE environment_id = $1 AND id = $2;

-- name: DeleteSavedAccountCohort :execrows
-- Members, closeouts, captures and queued notifications cascade.
DELETE FROM saved_account_cohorts
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: CountSavedRetentionFollowUpReturns :one
SELECT count(*)::bigint AS available, count(*) FILTER (WHERE EXISTS (
    SELECT 1 FROM analytics_events e
    WHERE e.environment_id = c.environment_id AND e.customer_id = m.customer_id
      AND e.name = sqlc.arg(name)::text AND e.properties @> sqlc.arg(filter)::jsonb
      AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
))::bigint AS returned
FROM saved_account_cohorts c
JOIN saved_account_cohort_members m ON m.cohort_id = c.id
JOIN platform_tenants t ON t.id = m.customer_id AND t.account_id = sqlc.arg(account_id)::uuid
WHERE c.environment_id = sqlc.arg(environment_id)::uuid AND c.id = sqlc.arg(cohort_id)::uuid;

-- name: AnalyticsNextStepCustomers :many
-- Each customer's first matching event after its previous step and by its
-- deadline. The arrays are parallel. exclude_browser is for experiments and
-- cohorts, which browser events never feed (ADR-20261205221000 §1).
SELECT u.customer_id::uuid AS customer_id, min(e.at)::timestamptz AS at
FROM (
    SELECT unnest(sqlc.arg(customer_ids)::uuid[]) AS customer_id, unnest(sqlc.arg(after_ats)::timestamptz[]) AS after_at,
           unnest(sqlc.arg(deadlines)::timestamptz[]) AS deadline
) u
JOIN analytics_events e ON e.customer_id = u.customer_id AND e.at > u.after_at AND e.at <= u.deadline
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.name = sqlc.arg(name)::text
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (NOT sqlc.arg(exclude_browser)::bool OR e.source <> 'browser')
GROUP BY u.customer_id;

-- name: AnalyticsFirstCustomerEventsAfter :many
-- At most one event per account. The arrays pair account IDs with their
-- completed funnel step timestamps.
SELECT u.customer_id::uuid AS customer_id, following_event.name, following_event.at
FROM (
    SELECT unnest(sqlc.arg(customer_ids)::uuid[]) AS customer_id,
           unnest(sqlc.arg(after_ats)::timestamptz[]) AS after_at
) u
CROSS JOIN LATERAL (
    SELECT e.name, e.at
    FROM analytics_events e
    WHERE e.environment_id = sqlc.arg(environment_id)::uuid
      AND e.customer_id = u.customer_id
      AND e.at > u.after_at AND e.at <= sqlc.arg(until_at)::timestamptz
    ORDER BY e.at, e.id
    LIMIT 1
) following_event;

-- name: AnalyticsNextStepSubjects :many
-- With resolve, a unit's events include those of its linked anonymous
-- identifiers (ADR-20261220100138 §2). Without it (experiments) browser
-- events are left out: anyone on a page can send them.
WITH u AS (
    SELECT unnest(sqlc.arg(subject_hashes)::bytea[]) AS subject_hash, unnest(sqlc.arg(after_ats)::timestamptz[]) AS after_at,
           unnest(sqlc.arg(deadlines)::timestamptz[]) AS deadline
), members AS (
    SELECT u.subject_hash AS unit, u.subject_hash AS member, u.after_at, u.deadline FROM u
    UNION ALL
    SELECT u.subject_hash, l.anonymous_hash, u.after_at, u.deadline
    FROM u JOIN analytics_subject_links l ON sqlc.arg(resolve)::bool
         AND l.environment_id = sqlc.arg(environment_id)::uuid AND l.subject_hash = u.subject_hash
)
SELECT m.unit::bytea AS subject_hash, min(e.at)::timestamptz AS at
FROM members m
JOIN analytics_events e ON e.environment_id = sqlc.arg(environment_id)::uuid AND e.subject_hash = m.member
     AND e.at > m.after_at AND e.at <= m.deadline
WHERE e.name = sqlc.arg(name)::text
  AND (sqlc.arg(resolve)::bool OR e.source <> 'browser')
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR EXISTS (
      SELECT 1 FROM analytics_subject_profiles sp
      WHERE sp.environment_id = sqlc.arg(environment_id)::uuid AND sp.subject_hash = m.unit AND sp.properties @> sqlc.arg(profile_filter)::jsonb
  ))
GROUP BY m.unit;

-- name: AnalyticsUnitFlagCustomers :many
-- Each customer's value for a flag on its earliest event in the range that
-- carries it.
SELECT DISTINCT ON (e.customer_id) e.customer_id, (e.flags->>sqlc.arg(flag)::text)::text AS value
FROM analytics_events e
WHERE e.customer_id = ANY(sqlc.arg(customer_ids)::uuid[])
  AND e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.flags->>sqlc.arg(flag)::text IS NOT NULL
ORDER BY e.customer_id, e.at;

-- name: AnalyticsUnitFlagSubjects :many
-- With resolve, a unit's earliest event may be one of its linked anonymous
-- identifiers' (ADR-20261220100138 §2).
WITH members AS (
    SELECT h AS unit, h AS member FROM unnest(sqlc.arg(subject_hashes)::bytea[]) AS h
    UNION ALL
    SELECT l.subject_hash, l.anonymous_hash FROM analytics_subject_links l
    WHERE sqlc.arg(resolve)::bool AND l.environment_id = sqlc.arg(environment_id)::uuid
      AND l.subject_hash = ANY(sqlc.arg(subject_hashes)::bytea[])
)
SELECT DISTINCT ON (m.unit) m.unit::bytea AS subject_hash, (e.flags->>sqlc.arg(flag)::text)::text AS value
FROM members m
JOIN analytics_events e ON e.environment_id = sqlc.arg(environment_id)::uuid AND e.subject_hash = m.member
WHERE e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
  AND e.flags->>sqlc.arg(flag)::text IS NOT NULL
  AND (sqlc.arg(resolve)::bool OR e.source <> 'browser')
ORDER BY m.unit, e.at;

-- name: AnalyticsReturnsCustomers :many
-- Customers of each cohort and breakdown value that sent the return event in
-- period k (1..periods) after their cohort's start. The arrays are parallel.
SELECT u.cohort::timestamptz AS cohort, u.breakdown::text AS breakdown, p.k::int AS period,
       count(DISTINCT u.customer_id)::bigint AS units
FROM (
    SELECT unnest(sqlc.arg(customer_ids)::uuid[]) AS customer_id, unnest(sqlc.arg(first_ats)::timestamptz[]) AS first_at,
           unnest(sqlc.arg(cohorts)::timestamptz[]) AS cohort, unnest(sqlc.arg(breakdowns)::text[]) AS breakdown
) u
JOIN analytics_events e ON e.customer_id = u.customer_id AND e.at > u.first_at
     AND e.at < u.cohort + make_interval(secs => sqlc.arg(period_seconds)::float8 * (sqlc.arg(periods)::int + 1))
CROSS JOIN LATERAL (SELECT floor(extract(epoch FROM e.at - u.cohort) / sqlc.arg(period_seconds)::float8)::int AS k) p
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.name = sqlc.arg(name)::text
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND p.k BETWEEN 1 AND sqlc.arg(periods)::int
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3;

-- name: AnalyticsReturnsSubjects :many
-- With resolve, a unit returns through any of its linked anonymous
-- identifiers' events too (ADR-20261220100138 §2).
WITH u0 AS (
    SELECT unnest(sqlc.arg(subject_hashes)::bytea[]) AS subject_hash, unnest(sqlc.arg(first_ats)::timestamptz[]) AS first_at,
           unnest(sqlc.arg(cohorts)::timestamptz[]) AS cohort, unnest(sqlc.arg(breakdowns)::text[]) AS breakdown
), u AS (
    SELECT u0.subject_hash, u0.subject_hash AS member, u0.first_at, u0.cohort, u0.breakdown FROM u0
    UNION ALL
    SELECT u0.subject_hash, l.anonymous_hash, u0.first_at, u0.cohort, u0.breakdown
    FROM u0 JOIN analytics_subject_links l ON sqlc.arg(resolve)::bool
         AND l.environment_id = sqlc.arg(environment_id)::uuid AND l.subject_hash = u0.subject_hash
)
SELECT u.cohort::timestamptz AS cohort, u.breakdown::text AS breakdown, p.k::int AS period,
       count(DISTINCT u.subject_hash)::bigint AS units
FROM u
JOIN analytics_events e ON e.environment_id = sqlc.arg(environment_id)::uuid AND e.subject_hash = u.member
     AND e.at > u.first_at
     AND e.at < u.cohort + make_interval(secs => sqlc.arg(period_seconds)::float8 * (sqlc.arg(periods)::int + 1))
CROSS JOIN LATERAL (SELECT floor(extract(epoch FROM e.at - u.cohort) / sqlc.arg(period_seconds)::float8)::int AS k) p
WHERE e.name = sqlc.arg(name)::text
  AND (sqlc.arg(resolve)::bool OR e.source <> 'browser')
  AND e.properties @> sqlc.arg(filter)::jsonb
  AND (sqlc.arg(profile_filter)::jsonb = '{}'::jsonb OR EXISTS (
      SELECT 1 FROM analytics_subject_profiles sp
      WHERE sp.environment_id = sqlc.arg(environment_id)::uuid AND sp.subject_hash = u.subject_hash AND sp.properties @> sqlc.arg(profile_filter)::jsonb
  ))
  AND p.k BETWEEN 1 AND sqlc.arg(periods)::int
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3;

-- name: AnalyticsCustomerTotals :many
-- Each listed customer's matching events in [from, until): how many and
-- the sum of their values (CUPED pre-period, ADR 20261119102741 §2).
-- Browser events never feed experiments, so they are left out.
SELECT customer_id::uuid AS customer_id, count(*)::bigint AS events, COALESCE(sum(value), 0)::float8 AS total
FROM analytics_events
WHERE environment_id = sqlc.arg(environment_id)::uuid
  AND name = sqlc.arg(name)::text
  AND properties @> sqlc.arg(filter)::jsonb
  AND at >= sqlc.arg(from_at)::timestamptz AND at < sqlc.arg(until_at)::timestamptz
  AND customer_id = ANY(sqlc.arg(customer_ids)::uuid[])
  AND source <> 'browser'
GROUP BY customer_id;

-- name: AnalyticsCohortDid :many
-- Customers with at least min_count matching events since since_at, in
-- customer order, at most max_rows (ADR 20261119102741 §3). Browser events
-- never feed cohorts (ADR-20261205221000 §1).
SELECT customer_id::uuid AS customer_id
FROM analytics_events
WHERE environment_id = sqlc.arg(environment_id)::uuid
  AND name = sqlc.arg(name)::text
  AND properties @> sqlc.arg(filter)::jsonb
  AND at >= sqlc.arg(since_at)::timestamptz
  AND source <> 'browser'
  AND customer_id IS NOT NULL
GROUP BY customer_id
HAVING count(*) >= sqlc.arg(min_count)::bigint
ORDER BY customer_id
LIMIT sqlc.arg(max_rows)::int;

-- name: AnalyticsCohortDidNot :many
-- Customers with any event since active_since that sent no matching event
-- since since_at, in customer order, at most max_rows. Browser events count
-- neither as activity nor as the event.
SELECT DISTINCT e.customer_id::uuid AS customer_id
FROM analytics_events e
WHERE e.environment_id = sqlc.arg(environment_id)::uuid
  AND e.at >= sqlc.arg(active_since)::timestamptz
  AND e.source <> 'browser'
  AND e.customer_id IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM analytics_events x
    WHERE x.environment_id = sqlc.arg(environment_id)::uuid AND x.customer_id = e.customer_id
      AND x.name = sqlc.arg(name)::text AND x.properties @> sqlc.arg(filter)::jsonb
      AND x.at >= sqlc.arg(since_at)::timestamptz
      AND x.source <> 'browser')
ORDER BY 1
LIMIT sqlc.arg(max_rows)::int;

-- name: AnalyticsRequestsByFlag :many
-- Requests, server errors and latency histogram buckets (5% log buckets,
-- flags.LatencyBucket) per value of one flag, from request telemetry
-- received in [from, until) for the project environment's apps.
SELECT (decision.e->>'value')::text AS value,
       (CASE WHEN t.latency_ms <= 0 THEN 0 ELSE ceil(ln(t.latency_ms + 1) / ln(1.05)) END)::int AS bucket,
       sum(t.count)::bigint AS requests,
       COALESCE(sum(t.count) FILTER (WHERE t.status >= 500 AND NOT t.platform_refusal), 0)::bigint AS errors
FROM request_telemetry t
JOIN apps a ON a.id = t.app_id
JOIN deployments d ON d.id = t.deployment_id
CROSS JOIN LATERAL jsonb_array_elements(t.flag_evidence) AS decision(e)
WHERE t.account_id = sqlc.arg(account_id)::uuid
  AND a.project_id = sqlc.arg(project_id)::uuid
  AND (d.scope = sqlc.arg(environment_slug)::text OR (d.scope = 'default' AND sqlc.arg(environment_slug)::text = 'production'))
  AND t.received_at >= sqlc.arg(received_from)::timestamptz
  AND t.received_at < sqlc.arg(received_until)::timestamptz
  AND decision.e->>'flag' = sqlc.arg(flag)::text
  AND decision.e->>'value' IS NOT NULL
  AND (sqlc.arg(config_version)::bigint = 0 OR (
    coalesce(a.preview_of_slug, '') = ''
    AND decision.e->>'config_version' = sqlc.arg(config_version)::bigint::text
  ))
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: DeleteExpiredAnalyticsEventsForPlan :execrows
-- Deletes up to max_rows of the oldest events of accounts on plan that are
-- older than cutoff.
DELETE FROM analytics_events
WHERE id IN (
    SELECT e.id FROM analytics_events e
    JOIN accounts a ON a.id = e.account_id
    WHERE e.at < sqlc.arg(cutoff)::timestamptz AND a.plan::text = sqlc.arg(plan)::text
    ORDER BY e.at
    LIMIT sqlc.arg(max_rows)::int
);

-- name: DeleteAnalyticsEventsOutsidePlans :execrows
-- Deletes up to max_rows events of accounts on a plan without analytics
-- retention in known_plans.
DELETE FROM analytics_events
WHERE id IN (
    SELECT e.id FROM analytics_events e
    JOIN accounts a ON a.id = e.account_id
    WHERE NOT (a.plan::text = ANY(sqlc.arg(known_plans)::text[]))
    ORDER BY e.at
    LIMIT sqlc.arg(max_rows)::int
);
