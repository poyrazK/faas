-- name: AnalyticsEventPaths :many
-- Anchor each customer once. Group full paths for the report, or page the
-- account matches for a literal prefix using the same observed population.
WITH anchors AS MATERIALIZED (
    SELECT DISTINCT ON (e.customer_id) e.customer_id, e.id, e.at AS started_at,
           e.at + make_interval(secs => sqlc.arg(window_seconds)::float8) AS closes_at
    FROM analytics_events e
    WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.name = sqlc.arg(event)::text
      AND e.customer_id IS NOT NULL
      AND e.at >= sqlc.arg(range_from)::timestamptz AND e.at < sqlc.arg(range_until)::timestamptz
    ORDER BY e.customer_id, e.at, e.id
    LIMIT sqlc.arg(anchor_limit)::int
), summary AS (
    SELECT count(*)::bigint AS anchors,
           count(*) FILTER (WHERE closes_at > sqlc.arg(range_until)::timestamptz)::bigint AS open_windows
    FROM anchors
), paths AS MATERIALIZED (
    SELECT a.customer_id, a.started_at, ARRAY(
        SELECT e.name
        FROM analytics_events e
        WHERE e.environment_id = sqlc.arg(environment_id)::uuid AND e.customer_id = a.customer_id
          AND e.at >= a.started_at AND (e.at, e.id) > (a.started_at, a.id) AND e.at < a.closes_at
        ORDER BY e.at, e.id
        LIMIT sqlc.arg(step_limit)::int
    )::text[] AS events
    FROM anchors a CROSS JOIN summary s
    WHERE a.closes_at <= sqlc.arg(range_until)::timestamptz AND s.anchors < sqlc.arg(anchor_limit)::int
), matches AS MATERIALIZED (
    SELECT p.* FROM paths p
    WHERE sqlc.arg(account_page)::boolean
      AND p.events[1:cardinality(sqlc.arg(prefix)::text[])] = sqlc.arg(prefix)::text[]
      AND (NOT sqlc.arg(terminal)::boolean OR cardinality(p.events) = cardinality(sqlc.arg(prefix)::text[]))
), page AS (
    SELECT m.* FROM matches m
    WHERE sqlc.narg(after_id)::uuid IS NULL OR m.customer_id > sqlc.narg(after_id)::uuid
    ORDER BY m.customer_id
    LIMIT sqlc.arg(page_limit)::int
), results AS (
    SELECT p.events, count(*)::bigint AS accounts, NULL::uuid AS customer_id, NULL::timestamptz AS started_at
    FROM paths p WHERE NOT sqlc.arg(account_page)::boolean GROUP BY p.events
    UNION ALL
    SELECT p.events, 0::bigint, p.customer_id, p.started_at FROM page p
)
SELECT s.anchors, s.open_windows, (SELECT count(*) FROM matches)::bigint AS matched_accounts,
       COALESCE(r.events, '{}')::text[] AS events, COALESCE(r.accounts, 0)::bigint AS accounts,
       r.customer_id, r.started_at
FROM summary s LEFT JOIN results r ON true
ORDER BY r.customer_id NULLS LAST;
