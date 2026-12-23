-- name: RecordFirstGitProductionVerification :one
UPDATE deployments d
SET stage_state = CASE
    WHEN stage_state->'first_git_production_proof'->>'verified' = 'true' THEN stage_state
    ELSE stage_state || jsonb_build_object('first_git_production_proof', sqlc.arg(proof)::jsonb)
END
FROM apps a
WHERE a.id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid
    AND a.slug = sqlc.arg(app_slug)::text AND a.status = 'active' AND a.deleted_at IS NULL
    AND a.visibility = 'internal' AND a.preview_of_slug IS NULL AND a.project_id IS NULL
    AND d.id = sqlc.arg(deployment_id)::uuid AND d.app_id = a.id AND d.deleted_at IS NULL
    AND d.commit_sha = sqlc.arg(commit_sha)::text AND d.kind = 'github' AND d.scope = 'default' AND d.status = 'live'
    AND d.traffic_percent = 0 AND d.traffic_percent_explicit
    AND d.stage_state->>'first_git_production_preview_id' = sqlc.arg(preview_id)::text
RETURNING (d.stage_state->'first_git_production_proof')::jsonb AS proof;
