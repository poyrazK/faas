-- name: ReleaseCauseIssues :many
-- The errors a release raised that the release before it did not, with the
-- newest occurrence's stack. Payloads can be large, so only the keys the
-- caller reads leave the database.
SELECT i.id, i.title, r.event_count, newest.evidence
FROM app_issues i
JOIN issue_releases r ON r.issue_id = i.id AND r.deployment_id = sqlc.arg(deployment_id)::uuid
CROSS JOIN LATERAL (
    SELECT jsonb_build_object('frames', e.payload->'frames', 'frame_order', e.payload->'frame_order',
        'causes', e.payload->'causes', 'route', e.payload->'route') AS evidence
    FROM issue_events e
    WHERE e.issue_id = i.id AND e.deployment_id = sqlc.arg(deployment_id)::uuid
    ORDER BY e.occurred_at DESC, e.id DESC
    LIMIT 1
) newest
WHERE i.app_id = sqlc.arg(app_id)::uuid
  AND NOT EXISTS (SELECT 1 FROM issue_releases b WHERE b.issue_id = i.id AND b.deployment_id = sqlc.arg(baseline_id)::uuid)
ORDER BY r.event_count DESC, i.id
LIMIT sqlc.arg(row_limit)::int;
