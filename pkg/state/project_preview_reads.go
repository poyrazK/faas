package state

import "context"

// ProjectPreviewState is the minimal production state required to identify
// release recovery and services that need the full cron planner.
type ProjectPreviewState struct {
	LiveID          string
	LatestID        string
	LatestScope     string
	LatestStatus    DeploymentStatus
	HasHTTPCrons    bool
	HasPreparedCron bool
}

// ProjectPreviewReader is an optional batched read seam for regular project
// previews. Store implementations without it use the existing read paths.
type ProjectPreviewReader interface {
	ReadProductionProjectPreview(ctx context.Context, projectID string, appIDs []string, inspectCrons bool) (map[string]ProjectPreviewState, error)
}

func (s *PgStore) ReadProductionProjectPreview(ctx context.Context, projectID string, appIDs []string, inspectCrons bool) (map[string]ProjectPreviewState, error) {
	out := make(map[string]ProjectPreviewState, len(appIDs))
	if len(appIDs) == 0 {
		return out, nil
	}
	// Keep deployment scope/ordering identical to LiveDeploymentForScope and
	// LatestDeployment. Return metadata only, never deployment manifests.
	rows, err := s.pool.Query(ctx, `
SELECT a.id::text, coalesce(live.id::text, ''), coalesce(latest.id::text, ''),
       coalesce(latest.scope, ''), coalesce(latest.status::text, ''),
       CASE WHEN $3::boolean THEN EXISTS (
            SELECT FROM crons c WHERE c.app_id=a.id AND cardinality(c.command)=0 AND c.deployment_scope=''
       ) ELSE false END,
       CASE WHEN $3::boolean THEN EXISTS (
            SELECT FROM deployment_cron_activations c WHERE c.app_id=a.id AND c.status='prepared'
       ) ELSE false END
FROM unnest($1::text[]) requested(id)
JOIN apps a ON a.id=requested.id::uuid
LEFT JOIN LATERAL (
    SELECT d.id FROM deployments d WHERE d.app_id=a.id AND d.scope=$4 AND d.status='live'
    ORDER BY (d.traffic_percent > 0) DESC, d.created_at DESC, d.id DESC LIMIT 1
) live ON true
LEFT JOIN LATERAL (
    SELECT d.id,d.scope,d.status FROM deployments d WHERE d.app_id=a.id
    ORDER BY d.created_at DESC LIMIT 1
) latest ON true
WHERE a.project_id=$2::text::uuid AND a.status<>'deleted' AND a.preview_of_slug IS NULL`,
		appIDs, projectID, inspectCrons, DefaultEnvScope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, latestStatus string
		var item ProjectPreviewState
		if err := rows.Scan(&id, &item.LiveID, &item.LatestID, &item.LatestScope, &latestStatus, &item.HasHTTPCrons, &item.HasPreparedCron); err != nil {
			return nil, err
		}
		item.LatestStatus = DeploymentStatus(latestStatus)
		out[id] = item
	}
	return out, rows.Err()
}
