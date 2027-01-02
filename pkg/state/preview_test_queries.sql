-- Agent tests of pull request previews (ADR-20270101160000).

-- name: SetPreviewTester :one
-- Turning automatic tests on does not test what is already deployed.
INSERT INTO app_preview_testers (app_id, account_id, integration_id, model, tasks, automatic, max_steps, logins, updated_by, enabled_at, updated_at)
VALUES (sqlc.arg(app_id), sqlc.arg(account_id), sqlc.arg(integration_id), sqlc.arg(model), sqlc.arg(tasks)::text[], sqlc.arg(automatic),
        sqlc.arg(max_steps), sqlc.arg(logins)::jsonb, sqlc.arg(updated_by), sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (app_id) DO UPDATE SET integration_id = EXCLUDED.integration_id, model = EXCLUDED.model, tasks = EXCLUDED.tasks,
    automatic = EXCLUDED.automatic, max_steps = EXCLUDED.max_steps, logins = EXCLUDED.logins, updated_by = EXCLUDED.updated_by,
    enabled_at = CASE WHEN app_preview_testers.automatic = 'off' THEN EXCLUDED.enabled_at ELSE app_preview_testers.enabled_at END,
    updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: GetPreviewTester :one
SELECT * FROM app_preview_testers WHERE app_id = sqlc.arg(app_id);

-- name: DeletePreviewTester :execrows
DELETE FROM app_preview_testers WHERE app_id = sqlc.arg(app_id);

-- name: LatestPullRequestPreview :one
-- A preview is an app of its own, or a build of the production app in the
-- pull request's environment branch.
SELECT d.id, COALESCE(d.commit_sha, '')::text AS commit_sha
FROM apps p
JOIN apps a ON a.id = p.id
    OR (a.preview_of_slug = p.slug AND a.account_id = p.account_id AND a.preview_pr_number = sqlc.arg(pr_number)::integer AND a.preview_pr_state = 'open')
JOIN deployments d ON d.app_id = a.id AND d.kind = 'preview' AND d.status = 'live' AND d.deleted_at IS NULL
WHERE p.id = sqlc.arg(app_id) AND a.status <> 'deleted'
  AND (a.id <> p.id OR EXISTS (
      SELECT 1 FROM project_environment_branches b JOIN project_environments e ON e.id = b.environment_id
      WHERE b.project_id = p.project_id AND b.pull_request_number = sqlc.arg(pr_number)::integer AND e.slug = d.scope AND b.expires_at > sqlc.arg(now)::timestamptz))
ORDER BY d.created_at DESC, d.id DESC
LIMIT 1;

-- name: RecordPreviewTests :execrows
-- A preview that went live is tested once for each pull request, or once for
-- each push. One that is being tested waits until that test ends.
INSERT INTO preview_tests (app_id, account_id, pr_number, deployment_id, commit_sha, tasks, next_attempt_at, created_at)
SELECT latest.app_id, latest.account_id, latest.pr_number, latest.deployment_id, latest.commit_sha, latest.tasks, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
FROM (
    SELECT DISTINCT ON (t.app_id, pr.number) t.app_id, t.account_id, t.tasks, t.automatic, pr.number AS pr_number,
           d.id AS deployment_id, COALESCE(d.commit_sha, '') AS commit_sha
    FROM app_preview_testers t
    JOIN apps p ON p.id = t.app_id AND p.status <> 'deleted'
    JOIN apps a ON a.status <> 'deleted' AND (a.id = p.id OR (a.preview_of_slug = p.slug AND a.account_id = p.account_id AND a.preview_pr_state = 'open'))
    JOIN deployments d ON d.app_id = a.id AND d.kind = 'preview' AND d.status = 'live' AND d.deleted_at IS NULL
    LEFT JOIN project_environments e ON a.id = p.id AND e.project_id = p.project_id AND e.slug = d.scope
    LEFT JOIN project_environment_branches b ON b.environment_id = e.id AND b.expires_at > sqlc.arg(now)::timestamptz
    CROSS JOIN LATERAL (SELECT CASE WHEN a.id = p.id THEN b.pull_request_number ELSE a.preview_pr_number END AS number) pr
    WHERE t.automatic <> 'off' AND pr.number > 0 AND d.created_at >= GREATEST(t.enabled_at, sqlc.arg(since)::timestamptz)
    ORDER BY t.app_id, pr.number, d.created_at DESC, d.id DESC
) latest
WHERE NOT EXISTS (
    SELECT 1 FROM preview_tests done WHERE done.app_id = latest.app_id AND done.pr_number = latest.pr_number
      AND (done.state IN ('queued', 'running') OR latest.automatic = 'pull_request' OR done.deployment_id = latest.deployment_id))
LIMIT sqlc.arg(max_rows)::integer
ON CONFLICT DO NOTHING;

-- name: CreatePreviewTest :one
INSERT INTO preview_tests (app_id, account_id, pr_number, deployment_id, commit_sha, tasks, requested_by, next_attempt_at, created_at)
VALUES (sqlc.arg(app_id), sqlc.arg(account_id), sqlc.arg(pr_number), sqlc.arg(deployment_id), sqlc.arg(commit_sha), sqlc.arg(tasks)::text[],
        sqlc.arg(requested_by), sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (app_id, pr_number) WHERE state IN ('queued', 'running') DO NOTHING
RETURNING *;

-- name: ClaimPreviewTests :many
-- Moving next_attempt_at forward is the lease; attempts tells a late worker
-- that another one took over.
UPDATE preview_tests t
SET attempts = t.attempts + 1, next_attempt_at = sqlc.arg(leased_until)::timestamptz
WHERE t.id IN (
    SELECT due.id FROM preview_tests due
    WHERE (due.state IN ('queued', 'running') OR due.comment_due) AND due.next_attempt_at <= sqlc.arg(now)::timestamptz
    ORDER BY due.next_attempt_at, due.id
    LIMIT sqlc.arg(max_rows)::integer
    FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: SavePreviewTest :execrows
UPDATE preview_tests SET state = sqlc.arg(state), detail = sqlc.arg(detail), deployment_id = sqlc.narg(deployment_id), commit_sha = sqlc.arg(commit_sha),
    sandbox_id = sqlc.arg(sandbox_id), run_id = sqlc.arg(run_id), report = sqlc.arg(report)::jsonb, comment_due = sqlc.arg(comment_due),
    comment_url = sqlc.arg(comment_url), started_at = sqlc.narg(started_at), finished_at = sqlc.narg(finished_at), next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts);

-- name: CancelPreviewTest :one
-- Raising attempts makes the worker that holds the test lose it.
UPDATE preview_tests SET state = 'cancelled', detail = sqlc.arg(detail), finished_at = sqlc.arg(now)::timestamptz, attempts = attempts + 1, comment_due = false
WHERE id = sqlc.arg(id) AND app_id = sqlc.arg(app_id) AND state IN ('queued', 'running')
RETURNING *;

-- name: GetPreviewTest :one
SELECT * FROM preview_tests WHERE id = sqlc.arg(id) AND app_id = sqlc.arg(app_id);

-- name: ListPreviewTests :many
SELECT * FROM preview_tests
WHERE app_id = sqlc.arg(app_id) AND (sqlc.arg(pr_number)::integer = 0 OR pr_number = sqlc.arg(pr_number)::integer)
ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: DeleteOldPreviewTests :execrows
-- The newest test of a pull request stays, so the pull request is not tested
-- again by itself.
DELETE FROM preview_tests t WHERE t.finished_at < sqlc.arg(before)::timestamptz AND NOT t.comment_due
  AND EXISTS (SELECT 1 FROM preview_tests newer WHERE newer.app_id = t.app_id AND newer.pr_number = t.pr_number AND newer.created_at > t.created_at);
