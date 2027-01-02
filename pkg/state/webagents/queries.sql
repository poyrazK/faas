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

-- name: SetTests :exec
UPDATE web_agents SET tests = $2 WHERE app_id = $1;

-- name: LockServices :one
SELECT services FROM web_agents WHERE app_id = $1 FOR UPDATE;

-- name: SetServices :exec
-- The running agent sees by pages_revision that there is something new.
UPDATE web_agents SET services = $2, pages_revision = pages_revision + 1, updated_at = now() WHERE app_id = $1;

-- name: Tests :one
SELECT tests FROM web_agents WHERE app_id = $1;

-- name: EndStaleRuns :exec
UPDATE web_agent_test_runs SET state = 'error', detail = sqlc.arg(detail), finished_at = now()
WHERE app_id = $1 AND state IN ('queued', 'running') AND active_at < sqlc.arg(before)::timestamptz;

-- name: ActiveRuns :one
SELECT count(*) FROM web_agent_test_runs WHERE app_id = $1 AND state IN ('queued', 'running');

-- name: LockAccountRuns :exec
SELECT pg_advisory_xact_lock(hashtextextended('web-agent-test-runs:' || sqlc.arg(account_id)::text, 0));

-- name: AccountRuns :one
SELECT count(*) FROM web_agent_test_runs r JOIN apps a ON a.id = r.app_id
WHERE a.account_id = $1 AND r.created_at > sqlc.arg(since)::timestamptz;

-- name: AddRun :one
INSERT INTO web_agent_test_runs (app_id, revision, settings, tests, url, publish) VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: DropOldRuns :exec
DELETE FROM web_agent_test_runs r WHERE r.app_id = $1 AND r.created_at < sqlc.arg(before)::timestamptz AND r.id NOT IN (
    SELECT k.id FROM web_agent_test_runs k WHERE k.app_id = $1 ORDER BY k.created_at DESC LIMIT sqlc.arg(kept));

-- name: SetRunInvocation :exec
UPDATE web_agent_test_runs SET invocation_id = $3 WHERE app_id = $1 AND id = $2;

-- name: Run :one
SELECT * FROM web_agent_test_runs WHERE app_id = $1 AND id = $2;

-- name: LockRun :one
SELECT * FROM web_agent_test_runs WHERE app_id = $1 AND id = $2 FOR UPDATE;

-- name: Runs :many
SELECT * FROM web_agent_test_runs WHERE app_id = $1 ORDER BY created_at DESC LIMIT sqlc.arg(kept);

-- name: ClaimRun :one
UPDATE web_agent_test_runs SET state = 'running', active_at = now() WHERE app_id = $1 AND id = $2 AND state = 'queued' RETURNING *;

-- name: SetRunResults :exec
UPDATE web_agent_test_runs SET results = $3, active_at = now() WHERE app_id = $1 AND id = $2;

-- name: FinishRun :exec
UPDATE web_agent_test_runs SET state = $3, published_revision = $4, detail = $5, finished_at = now() WHERE app_id = $1 AND id = $2;

-- name: EndRun :exec
UPDATE web_agent_test_runs SET state = 'error', detail = $3, finished_at = now()
WHERE app_id = $1 AND id = $2 AND state = 'queued';
