-- Platform tenant end users as digests (ADR-20261209093623 slice 3).

-- name: AccountSubjectKeyEnsure :exec
-- Creates the account's digest key once; a concurrent insert keeps the first.
INSERT INTO account_subject_keys (account_id, key_sealed) VALUES (sqlc.arg(account_id), sqlc.arg(key_sealed))
ON CONFLICT (account_id) DO NOTHING;

-- name: AccountSubjectKeyGet :one
SELECT key_sealed FROM account_subject_keys WHERE account_id = sqlc.arg(account_id);

-- name: PlatformTenantUserMinuteAdd :exec
INSERT INTO platform_tenant_user_minutes
       (account_id, platform_tenant_id, app_id, subject_digest, window_start, request_count, error_count)
VALUES (sqlc.arg(account_id), sqlc.arg(platform_tenant_id), sqlc.arg(app_id), sqlc.arg(subject_digest),
        sqlc.arg(window_start), sqlc.arg(request_count), sqlc.arg(error_count))
ON CONFLICT (account_id, platform_tenant_id, app_id, window_start, subject_digest) DO UPDATE
SET request_count = platform_tenant_user_minutes.request_count + EXCLUDED.request_count,
    error_count = platform_tenant_user_minutes.error_count + EXCLUDED.error_count,
    updated_at = now();

-- name: Customer360TenantUsers :many
-- Each app's distinct users of the tenant over the window, and how many of
-- them had at least one failed request.
SELECT app_id, count(DISTINCT subject_digest)::bigint AS users,
       count(DISTINCT subject_digest) FILTER (WHERE error_count > 0)::bigint AS affected_users
FROM platform_tenant_user_minutes
WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY app_id;

-- name: Customer360UserActivity :many
-- One user's requests per app for the tenant over the window.
SELECT app_id, sum(request_count)::bigint AS requests, sum(error_count)::bigint AS errors,
       max(window_start)::timestamptz AS last_seen
FROM platform_tenant_user_minutes
WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id)
  AND subject_digest = sqlc.arg(subject_digest)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY app_id
ORDER BY app_id;
