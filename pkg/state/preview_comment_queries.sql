-- Comments on preview pages (ADR-20270101170000).

-- name: CreatePreviewCommentLink :one
INSERT INTO preview_comment_links (app_id, account_id, preview_app_id, deployment_id, pr_number, token_digest, external, author, created_by, created_by_account_id, created_at, expires_at)
SELECT sqlc.arg(app_id), sqlc.arg(account_id), d.app_id, d.id, sqlc.arg(pr_number), sqlc.arg(token_digest), sqlc.arg(external), sqlc.arg(author),
       sqlc.arg(created_by), sqlc.arg(created_by_account_id), sqlc.arg(now), sqlc.arg(expires_at)
FROM deployments d
WHERE d.id = sqlc.arg(deployment_id)
RETURNING *;

-- name: DeletePreviewCommentLinks :execrows
-- pr_number 0 is every pull request.
DELETE FROM preview_comment_links
WHERE app_id = sqlc.arg(app_id) AND (sqlc.arg(pr_number)::integer = 0 OR pr_number = sqlc.arg(pr_number)::integer);

-- name: DeleteExpiredPreviewCommentLinks :execrows
DELETE FROM preview_comment_links WHERE expires_at < sqlc.arg(before)::timestamptz;

-- name: AuthorizePreviewCommentLink :one
-- The link works while its release serves, the preview is open and the person
-- who made it may still use the app.
SELECT l.* FROM preview_comment_links l
JOIN deployments d ON d.id = l.deployment_id
JOIN apps p ON p.id = l.preview_app_id
JOIN apps a ON a.id = l.app_id
LEFT JOIN orgs o ON o.id = a.org_id
WHERE l.token_digest = sqlc.arg(token_digest) AND l.deployment_id = sqlc.arg(deployment_id) AND l.preview_app_id = sqlc.arg(preview_app_id)
  AND l.expires_at > sqlc.arg(now)::timestamptz
  AND d.status = 'live' AND d.deleted_at IS NULL AND p.deleted_at IS NULL AND a.deleted_at IS NULL
  AND (p.id = a.id OR p.preview_pr_state = 'open')
  AND (p.preview_expires_at IS NULL OR p.preview_expires_at > sqlc.arg(now)::timestamptz)
  AND CASE WHEN o.id IS NULL OR o.personal_org THEN a.account_id = l.created_by_account_id
      ELSE EXISTS (SELECT 1 FROM org_memberships m WHERE m.org_id = o.id AND m.account_id = l.created_by_account_id AND m.removed_at IS NULL) END;

-- name: CreatePreviewComment :one
-- The counts keep one link, and one pull request, from filling the table.
INSERT INTO preview_comments (app_id, account_id, deployment_id, link_id, pr_number, commit_sha, page, selector, element_text, x, y, viewport_width,
    body, author, external, next_attempt_at, created_at, changed_at)
SELECT l.app_id, l.account_id, l.deployment_id, l.id, l.pr_number, COALESCE(d.commit_sha, ''), sqlc.arg(page), sqlc.arg(selector), sqlc.arg(element_text),
    sqlc.arg(x), sqlc.arg(y), sqlc.arg(viewport_width), sqlc.arg(body), sqlc.arg(author), l.external, sqlc.arg(now), sqlc.arg(now), sqlc.arg(now)
FROM preview_comment_links l JOIN deployments d ON d.id = l.deployment_id
WHERE l.id = sqlc.arg(link_id)
  AND (SELECT count(*) FROM preview_comments c WHERE c.link_id = l.id) < sqlc.arg(max_link)::bigint
  AND (SELECT count(*) FROM preview_comments c WHERE c.app_id = l.app_id AND c.pr_number = l.pr_number) < sqlc.arg(max_pull_request)::bigint
RETURNING *;

-- name: ListPreviewComments :many
-- Newest first. pr_number 0 is every pull request, an empty state is both.
SELECT * FROM preview_comments
WHERE app_id = sqlc.arg(app_id) AND (sqlc.arg(pr_number)::integer = 0 OR pr_number = sqlc.arg(pr_number)::integer)
  AND (sqlc.arg(state)::text = '' OR state = sqlc.arg(state)::text)
ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(max_rows)::integer;

-- name: GetPreviewComment :one
SELECT * FROM preview_comments WHERE id = sqlc.arg(id) AND app_id = sqlc.arg(app_id);

-- name: SetPreviewCommentState :one
-- A note already in the state keeps who changed it. github_due is claimed
-- again because the pull request still shows the old state.
UPDATE preview_comments SET state = sqlc.arg(state), resolved_by = sqlc.arg(resolved_by), resolved_at = sqlc.narg(resolved_at),
    github_due = true, next_attempt_at = sqlc.arg(now), changed_at = sqlc.arg(now), attempts = attempts + 1
WHERE id = sqlc.arg(id) AND app_id = sqlc.arg(app_id) AND state <> sqlc.arg(state)
RETURNING *;

-- name: ClaimPreviewComments :many
-- max_app keeps one app's notes from filling the batch.
UPDATE preview_comments SET attempts = attempts + 1, next_attempt_at = sqlc.arg(leased_until)
WHERE id IN (
    SELECT c.id FROM preview_comments c
    JOIN (SELECT due.id, row_number() OVER (PARTITION BY due.app_id ORDER BY due.next_attempt_at, due.id) AS place
          FROM preview_comments due WHERE due.github_due AND due.next_attempt_at <= sqlc.arg(now)::timestamptz) ranked ON ranked.id = c.id
    WHERE ranked.place <= sqlc.arg(max_app)::bigint AND c.github_due AND c.next_attempt_at <= sqlc.arg(now)::timestamptz
    ORDER BY c.next_attempt_at, c.id LIMIT sqlc.arg(max_rows)::integer FOR UPDATE OF c SKIP LOCKED)
RETURNING *;

-- name: FinishPreviewCommentGitHub :execrows
-- attempts: a claim that was taken over, or a changed state, records nothing.
UPDATE preview_comments SET github_due = sqlc.arg(due), github_url = sqlc.arg(github_url), next_attempt_at = sqlc.arg(next_attempt_at)
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts);

-- name: DeleteOldPreviewComments :execrows
DELETE FROM preview_comments WHERE created_at < sqlc.arg(before)::timestamptz;
