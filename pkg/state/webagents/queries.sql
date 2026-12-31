-- name: Ensure :exec
INSERT INTO web_agents (app_id, hosted) VALUES ($1, $2)
ON CONFLICT (app_id) DO NOTHING;

-- name: SaveVersion :exec
INSERT INTO web_agent_versions (app_id, revision, settings) VALUES ($1, $2, $3)
ON CONFLICT (app_id, revision) DO NOTHING;

-- name: Get :one
SELECT w.*, (SELECT count(*) FROM web_agent_pages p WHERE p.app_id = w.app_id)::int AS pages
FROM web_agents w WHERE w.app_id = $1;

-- name: Lock :one
SELECT revision, settings FROM web_agents WHERE app_id = $1 FOR UPDATE;

-- name: SetSettings :exec
UPDATE web_agents SET settings = $2, revision = revision + 1, updated_at = now() WHERE app_id = $1;

-- name: DropOldVersions :exec
DELETE FROM web_agent_versions v WHERE v.app_id = $1 AND v.revision <= $2;

-- name: Versions :many
SELECT revision, settings, created_at FROM web_agent_versions WHERE app_id = $1 ORDER BY revision DESC;

-- name: Version :one
SELECT settings FROM web_agent_versions WHERE app_id = $1 AND revision = $2;

-- name: Pages :many
SELECT url, title, text FROM web_agent_pages WHERE app_id = $1 ORDER BY position;

-- name: DeletePages :exec
DELETE FROM web_agent_pages WHERE app_id = $1;

-- name: AddPages :exec
INSERT INTO web_agent_pages (app_id, position, url, title, text)
SELECT sqlc.arg(app_id)::uuid, n - 1, (sqlc.arg(urls)::text[])[n], (sqlc.arg(titles)::text[])[n], (sqlc.arg(texts)::text[])[n]
FROM generate_series(1, cardinality(sqlc.arg(urls)::text[])) AS n;

-- name: SetSite :exec
UPDATE web_agents SET site_url = $2, site_more = $3, site_read_at = CASE WHEN $2::text = '' THEN NULL ELSE now() END,
    pages_revision = pages_revision + 1, updated_at = now()
WHERE app_id = $1;

-- name: LockAccountReads :exec
SELECT pg_advisory_xact_lock(hashtextextended('web-agent-site-reads:' || sqlc.arg(account_id)::text, 0));

-- name: AccountReads :one
SELECT coalesce(sum(w.reads), 0)::int FROM web_agents w JOIN apps a ON a.id = w.app_id
WHERE a.account_id = $1 AND w.reads_hour = sqlc.arg(hour)::timestamptz;

-- name: TakeRead :exec
UPDATE web_agents SET reads = CASE WHEN reads_hour = sqlc.arg(hour)::timestamptz THEN reads + 1 ELSE 1 END, reads_hour = sqlc.arg(hour)::timestamptz
WHERE app_id = $1;

-- name: Seen :exec
UPDATE web_agents SET seen_revision = $2, seen_at = now()
WHERE app_id = $1 AND (seen_revision IS DISTINCT FROM $2 OR seen_at IS NULL OR seen_at < now() - interval '1 minute');
