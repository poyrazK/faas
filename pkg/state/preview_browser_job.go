package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBrowserJobReader interface {
	PreviewBrowserJobTriggers(context.Context, PreviewBrowserSelection) (map[int64]api.PreviewBrowserWorkload, error)
}

// PreviewBrowserJobTriggers maps only selected releases at the current PR
// head. Reused releases at earlier commits cannot trigger this check.
func (s *PgStore) PreviewBrowserJobTriggers(ctx context.Context, selection PreviewBrowserSelection) (map[int64]api.PreviewBrowserWorkload, error) {
	workloads := make(map[string]api.PreviewBrowserWorkload)
	ids := make([]string, 0, len(selection.Workloads))
	for _, workload := range selection.Workloads {
		if workload.CommitSHA == selection.Set.CommitSHA {
			workloads[workload.DeploymentID] = workload
			ids = append(ids, workload.DeploymentID)
		}
	}
	triggers := make(map[int64]api.PreviewBrowserWorkload)
	if len(ids) == 0 {
		return triggers, nil
	}
	rows, err := s.pool.Query(ctx, `
		select g.github_deployment_id, d.id::text
		from unnest($1::text[]) selected(id)
		join deployments d on d.id = selected.id::uuid
		join github_deployments g on g.deployment_id = d.id
		where d.kind = 'preview' and d.pr_number = $2
		  and d.status = 'live' and d.deleted_at is null and d.commit_sha = $3
		  and g.github_deployment_id > 0`, ids, selection.Set.PRNumber, selection.Set.CommitSHA)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var providerID int64
		var deploymentID string
		if err := rows.Scan(&providerID, &deploymentID); err != nil {
			return nil, err
		}
		triggers[providerID] = workloads[deploymentID]
	}
	return triggers, rows.Err()
}
