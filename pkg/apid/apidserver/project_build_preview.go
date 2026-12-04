package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// refineProductionBuildPreview uses the same source/config diff, production
// recovery and cron planning as a normal project apply, without writing state.
func (s *server) refineProductionBuildPreview(ctx context.Context, acct state.Account, plan *scanPlanResponse, project state.Project, scan reposcan.Result, apps []state.App, exclude map[string]bool, noTriggers bool, crons []planCron) error {
	changed := reconcile.PreviewWorkloadUpdates(scan, project, apps, exclude)
	selected := selectedProjectManifestApps(scan.Workloads, apps)
	recovery, err := productionAppsWithoutRelease(ctx, s.store, selected, nil, changed)
	if err != nil {
		return err
	}
	changed = append(changed, recovery...)
	if !noTriggers {
		changed, _ = s.planProjectDeploymentCrons(ctx, acct, selected, nil, changed, crons)
	}
	buildIDs := make(map[string]bool, len(changed))
	for _, app := range changed {
		buildIDs[app.ID] = true
	}
	will := make([]api.PlanAffectedApp, 0, len(plan.WillDeploy))
	for _, app := range plan.WillDeploy {
		if app.Action == "create" || buildIDs[app.ID] {
			will = append(will, app)
			continue
		}
		app.Action = "noop"
		plan.Unaffected = append(plan.Unaffected, app)
	}
	plan.WillDeploy = will
	return nil
}
