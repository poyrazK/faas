-- name: InsertGitHubWebhookDelivery :execrows
INSERT INTO github_webhook_deliveries
    (delivery_id, event_type, payload, installation_id, repo_full_name, commit_sha, push_ref)
VALUES (sqlc.arg(delivery_id), sqlc.arg(event_type), sqlc.arg(payload), sqlc.narg(installation_id),
        sqlc.narg(repo_full_name), sqlc.narg(commit_sha), sqlc.narg(push_ref))
ON CONFLICT (delivery_id) DO NOTHING;

-- name: ListGitHubPushReleaseDeliveries :many
SELECT d.delivery_id,
       (CASE WHEN t.status = 'succeeded' THEN 'succeeded' ELSE d.status END)::text AS status,
       (CASE WHEN t.status = 'succeeded' THEN t.skip_reason ELSE '' END)::text AS skip_reason,
       coalesce(d.push_ref, '')::text AS push_ref
FROM github_webhook_deliveries d
JOIN apps a ON a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id) AND a.status <> 'deleted'
LEFT JOIN projects p ON p.id = a.project_id AND p.account_id = a.account_id
LEFT JOIN github_delivery_targets t ON t.delivery_id = d.delivery_id AND t.account_id = a.account_id
WHERE coalesce(a.github_install_id, p.install_id) = d.installation_id
  AND coalesce(nullif(a.github_repo_full_name, ''), p.repo_full_name) = d.repo_full_name
  AND d.installation_id = sqlc.arg(installation_id)::bigint AND d.repo_full_name = sqlc.arg(repository)::text
  AND d.commit_sha = sqlc.arg(commit_sha)::text
  AND d.event_type = 'push' AND (d.push_ref = sqlc.arg(push_ref)::text OR d.push_ref IS NULL)
ORDER BY d.received_at DESC, d.delivery_id
LIMIT sqlc.arg(max_deliveries)::integer;

-- name: ListGitHubPushReleaseDeployments :many
SELECT d.id::text AS deployment_id, b.id::text AS build_id, d.status, b.status AS build_status, d.api_hosting_receipt, d.stage_state
FROM deployments d
JOIN builds b ON b.id = d.build_id AND b.deployment_id = d.id
JOIN apps a ON a.id = d.app_id AND a.account_id = sqlc.arg(account_id) AND a.status <> 'deleted'
LEFT JOIN projects p ON p.id = a.project_id AND p.account_id = a.account_id
WHERE coalesce(a.github_install_id, p.install_id) = d.github_installation_id
  AND coalesce(nullif(a.github_repo_full_name, ''), p.repo_full_name) = sqlc.arg(repository)::text
  AND d.app_id = sqlc.arg(app_id) AND d.github_installation_id = sqlc.arg(installation_id)::bigint
  AND d.commit_sha = sqlc.arg(commit_sha)::text
  AND d.kind = 'github' AND d.scope = 'default' AND d.github_source_ref = sqlc.arg(branch)::text
  AND lower(d.source_url) IN (lower('https://codeload.github.com/' || sqlc.arg(repository)::text || '/tar.gz/' || sqlc.arg(commit_sha)::text),
                             lower('github://' || sqlc.arg(repository)::text || '@' || sqlc.arg(commit_sha)::text))
  AND d.id = ANY(sqlc.arg(deployment_ids)::uuid[]);

-- name: RecordGitHubCIReleaseHandoff :execrows
INSERT INTO github_ci_release_handoffs (app_id, repository_id, ci_run_id, ci_attempt, deploy_run_id, deploy_attempt, branch, commit_sha)
SELECT a.id, sqlc.arg(repository_id)::bigint, sqlc.arg(ci_run_id)::bigint, sqlc.arg(ci_attempt)::bigint,
       sqlc.arg(deploy_run_id)::bigint, sqlc.arg(deploy_attempt)::bigint, sqlc.arg(branch)::text, sqlc.arg(commit_sha)::text
  FROM apps a
 WHERE a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id)
   AND a.github_repo_id = sqlc.arg(repository_id)::bigint AND a.status <> 'deleted'
ON CONFLICT (app_id, repository_id, ci_run_id, ci_attempt, deploy_run_id, deploy_attempt)
DO UPDATE SET branch = excluded.branch
 WHERE github_ci_release_handoffs.branch = excluded.branch
   AND github_ci_release_handoffs.commit_sha = excluded.commit_sha;

-- name: ListGitHubCIReleaseHandoffs :many
SELECT h.deploy_run_id, h.deploy_attempt
  FROM github_ci_release_handoffs h
  JOIN apps a ON a.id = h.app_id AND a.github_repo_id = h.repository_id
 WHERE h.app_id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id) AND a.status <> 'deleted'
   AND h.repository_id = sqlc.arg(repository_id)::bigint
   AND h.ci_run_id = sqlc.arg(ci_run_id)::bigint AND h.ci_attempt = sqlc.arg(ci_attempt)::bigint
   AND h.branch = sqlc.arg(branch)::text AND h.commit_sha = sqlc.arg(commit_sha)::text
   AND (sqlc.arg(deploy_run_id)::bigint = 0
        OR (h.deploy_run_id = sqlc.arg(deploy_run_id)::bigint AND h.deploy_attempt = sqlc.arg(deploy_attempt)::bigint))
 ORDER BY h.deploy_run_id DESC, h.deploy_attempt DESC
 LIMIT 101;
