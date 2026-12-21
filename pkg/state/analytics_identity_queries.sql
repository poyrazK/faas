-- Product analytics identity (ADR-20261220100138 §1).

-- name: LockAnalyticsSubjectLinks :exec
-- Serializes identifies per environment so the one-level rule holds under
-- concurrent batches.
SELECT pg_advisory_xact_lock(hashtextextended('analytics-subject-links:' || sqlc.arg(environment_id)::uuid::text, 0));

-- name: GetAnalyticsSubjectLink :one
SELECT subject_hash, source FROM analytics_subject_links
WHERE environment_id = sqlc.arg(environment_id)::uuid AND anonymous_hash = sqlc.arg(anonymous_hash)::bytea;

-- name: AnalyticsSubjectLinkRoles :one
-- Whether a hash is already an anonymous identifier, how many anonymous
-- identifiers link to it, and whether it has a profile (it is a user).
SELECT EXISTS (SELECT 1 FROM analytics_subject_links a
               WHERE a.environment_id = sqlc.arg(environment_id)::uuid AND a.anonymous_hash = sqlc.arg(hash)::bytea)::bool AS is_anonymous,
       (SELECT count(*) FROM analytics_subject_links t
        WHERE t.environment_id = sqlc.arg(environment_id)::uuid AND t.subject_hash = sqlc.arg(hash)::bytea)::bigint AS linked,
       EXISTS (SELECT 1 FROM analytics_subject_profiles p
               WHERE p.environment_id = sqlc.arg(environment_id)::uuid AND p.subject_hash = sqlc.arg(hash)::bytea)::bool AS has_profile;

-- name: UpsertAnalyticsSubjectLink :exec
INSERT INTO analytics_subject_links (environment_id, anonymous_hash, subject_hash, source, linked_at)
VALUES (sqlc.arg(environment_id)::uuid, sqlc.arg(anonymous_hash)::bytea, sqlc.arg(subject_hash)::bytea,
        sqlc.arg(source)::text, sqlc.arg(linked_at)::timestamptz)
ON CONFLICT (environment_id, anonymous_hash) DO UPDATE
SET subject_hash = EXCLUDED.subject_hash, source = EXCLUDED.source, linked_at = EXCLUDED.linked_at;

-- name: DeleteExpiredAnalyticsSubjectLinksForPlan :execrows
-- Deletes up to max_rows links of accounts on plan made before cutoff whose
-- anonymous identifier has no event at or after cutoff: a link lives as long
-- as an event it resolves.
DELETE FROM analytics_subject_links
WHERE (environment_id, anonymous_hash) IN (
    SELECT l.environment_id, l.anonymous_hash FROM analytics_subject_links l
    JOIN project_environments pe ON pe.id = l.environment_id
    JOIN accounts a ON a.id = pe.account_id
    WHERE l.linked_at < sqlc.arg(cutoff)::timestamptz AND a.plan::text = sqlc.arg(plan)::text
      AND NOT EXISTS (SELECT 1 FROM analytics_events e
                      WHERE e.environment_id = l.environment_id AND e.subject_hash = l.anonymous_hash
                        AND e.at >= sqlc.arg(cutoff)::timestamptz)
    ORDER BY l.linked_at
    LIMIT sqlc.arg(max_rows)::int
);

-- name: DeleteAnalyticsSubjectLinksOutsidePlans :execrows
-- Deletes up to max_rows links of accounts on a plan without analytics
-- retention in known_plans.
DELETE FROM analytics_subject_links
WHERE (environment_id, anonymous_hash) IN (
    SELECT l.environment_id, l.anonymous_hash FROM analytics_subject_links l
    JOIN project_environments pe ON pe.id = l.environment_id
    JOIN accounts a ON a.id = pe.account_id
    WHERE NOT (a.plan::text = ANY(sqlc.arg(known_plans)::text[]))
    LIMIT sqlc.arg(max_rows)::int
);

-- name: GetAnalyticsSubjectProfile :one
SELECT properties, first_seen, last_seen FROM analytics_subject_profiles
WHERE environment_id = sqlc.arg(environment_id)::uuid AND subject_hash = sqlc.arg(subject_hash)::bytea
FOR UPDATE;

-- name: CountAnalyticsSubjectProfiles :one
SELECT count(*)::bigint FROM analytics_subject_profiles
WHERE environment_id = sqlc.arg(environment_id)::uuid;

-- name: UpsertAnalyticsSubjectProfile :exec
INSERT INTO analytics_subject_profiles (environment_id, subject_hash, properties, first_seen, last_seen)
VALUES (sqlc.arg(environment_id)::uuid, sqlc.arg(subject_hash)::bytea, sqlc.arg(properties)::jsonb,
        sqlc.arg(seen_at)::timestamptz, sqlc.arg(seen_at)::timestamptz)
ON CONFLICT (environment_id, subject_hash) DO UPDATE
SET properties = EXCLUDED.properties,
    last_seen = GREATEST(analytics_subject_profiles.last_seen, EXCLUDED.last_seen);

-- name: AnalyticsProfileKeysKnown :many
SELECT key FROM analytics_profile_keys
WHERE environment_id = sqlc.arg(environment_id)::uuid AND key = ANY(sqlc.arg(keys)::text[]);

-- name: AddAnalyticsProfileKey :execrows
-- Registers a profile key while the environment holds fewer than max_keys.
INSERT INTO analytics_profile_keys (environment_id, key)
SELECT sqlc.arg(environment_id)::uuid, sqlc.arg(key)::text
WHERE (SELECT count(*) FROM analytics_profile_keys k WHERE k.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_keys)::bigint
ON CONFLICT (environment_id, key) DO NOTHING;

-- name: DeleteExpiredAnalyticsSubjectProfilesForPlan :execrows
-- Deletes up to max_rows profiles of accounts on plan last set before
-- cutoff whose user has no event at or after cutoff, under its own hash or
-- an anonymous identifier linked to it: an active user keeps its profile.
DELETE FROM analytics_subject_profiles
WHERE (environment_id, subject_hash) IN (
    SELECT p.environment_id, p.subject_hash FROM analytics_subject_profiles p
    JOIN project_environments pe ON pe.id = p.environment_id
    JOIN accounts a ON a.id = pe.account_id
    WHERE p.last_seen < sqlc.arg(cutoff)::timestamptz AND a.plan::text = sqlc.arg(plan)::text
      AND NOT EXISTS (SELECT 1 FROM analytics_events e
                      WHERE e.environment_id = p.environment_id AND e.subject_hash = p.subject_hash
                        AND e.at >= sqlc.arg(cutoff)::timestamptz)
      AND NOT EXISTS (SELECT 1 FROM analytics_subject_links l
                      JOIN analytics_events e ON e.environment_id = l.environment_id AND e.subject_hash = l.anonymous_hash
                      WHERE l.environment_id = p.environment_id AND l.subject_hash = p.subject_hash
                        AND e.at >= sqlc.arg(cutoff)::timestamptz)
    ORDER BY p.last_seen
    LIMIT sqlc.arg(max_rows)::int
);

-- name: DeleteAnalyticsSubjectProfilesOutsidePlans :execrows
-- Deletes up to max_rows profiles of accounts on a plan without analytics
-- retention in known_plans.
DELETE FROM analytics_subject_profiles
WHERE (environment_id, subject_hash) IN (
    SELECT p.environment_id, p.subject_hash FROM analytics_subject_profiles p
    JOIN project_environments pe ON pe.id = p.environment_id
    JOIN accounts a ON a.id = pe.account_id
    WHERE NOT (a.plan::text = ANY(sqlc.arg(known_plans)::text[]))
    LIMIT sqlc.arg(max_rows)::int
);
