package apidserver

import (
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/featurehints"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectBuildConfigurations describes app-wide settings applied outside the
// build diff. Keep the values themselves out of the receipt.
func (s *server) projectBuildConfigurations(ctx context.Context, acct state.Account, req scanPlanRequest, plan *scanPlanResponse, workloads []reposcan.Workload, apps []state.App) (map[string][]string, error) {
	imports := make(map[string]bool)
	for _, w := range plan.Workloads {
		imports[w.Name] = len(w.ImportedEnvKeys) > 0
	}
	config := make(map[string][]string)
	for _, w := range workloads {
		app, ok := projectAppByWorkload(apps, w.Name)
		if !ok {
			continue
		}
		var changes []string
		if w.AppProtocol != "" && w.AppProtocol != app.AppProtocol {
			changes = append(changes, "app protocol")
		}
		if w.Streaming != nil && *w.Streaming != app.StreamingEnabled {
			changes = append(changes, "streaming")
		}
		if w.WakeAhead != nil {
			if store, ok := s.store.(state.ServiceWakeAheadStore); ok {
				current, err := store.GetServiceWakeAhead(ctx, app.AccountID, app.ID)
				if err != nil {
					return nil, err
				}
				if current.UpdatedAt.IsZero() || current.Enabled != *w.WakeAhead {
					changes = append(changes, "wake-ahead")
				}
			} else {
				changes = append(changes, "wake-ahead")
			}
		}
		if req.Environment == "" {
			if _, _, change := projectServiceAccessTarget(w, app, acct.Plan); change {
				changes = append(changes, "public URL access")
			}
			if reposcan.NewWorkloadVisibility(w) == api.AppVisibilityInternal && api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityInternal {
				changes = append(changes, "visibility")
			}
		}
		if imports[w.Name] {
			changes = append(changes, "environment imports")
		}
		if len(req.InitialSecrets[w.Name]) > 0 {
			changes = append(changes, "initial secret configuration")
		}
		if len(changes) > 0 {
			config[app.Slug] = changes
		}
	}
	return config, nil
}

// refineProductionBuildPreview uses the same source/config diff, production
// recovery and cron planning as a normal project apply, without writing state.
func (s *server) refineProductionBuildPreview(ctx context.Context, acct state.Account, plan *scanPlanResponse, project state.Project, scan reposcan.Result, apps []state.App, exclude map[string]bool, noTriggers bool, crons []planCron, config map[string][]string) error {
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
	projectBuildPartition(plan, config, func(app api.PlanAffectedApp) (bool, bool) {
		return app.Action == "create" || buildIDs[app.ID], false
	})
	plan.FeatureHints = append(plan.FeatureHints, api.FeatureHint{
		ID:      featurehints.IDProjectApplyOnlySecrets,
		Applied: "This preview does not include configuration supplied only at apply time. An apply with a project secrets bundle can create deployments for selected services even if their source is unchanged.",
	})
	return nil
}

// recordProductionAcceptedBuilds classifies the apply receipt from actual
// submissions, not the pre-apply guess. Failed admissions remain in Builds.
func recordProductionAcceptedBuilds(plan *scanPlanResponse, builds []appliedBuild, added []state.App, config map[string][]string) {
	bySlug := make(map[string]appliedBuild, len(builds))
	for _, build := range builds {
		bySlug[build.Slug] = build
	}
	projectBuildPartition(plan, config, func(app api.PlanAffectedApp) (bool, bool) {
		build, attempted := bySlug[app.Slug]
		delete(bySlug, app.Slug)
		return build.DeploymentID != "", attempted
	})
	// Use the accepted identity if reconcile allocated a different slug.
	created := make(map[string]bool, len(added))
	for _, app := range added {
		created[app.ID] = true
	}
	names := make([]string, 0, len(bySlug))
	for slug := range bySlug {
		names = append(names, slug)
	}
	slices.Sort(names)
	for _, slug := range names {
		build := bySlug[slug]
		if build.DeploymentID != "" {
			row := api.PlanAffectedApp{Slug: slug, ID: build.AppID, Action: "update"}
			if created[build.AppID] {
				row.Action, row.ID = "create", ""
			}
			plan.WillDeploy = append(plan.WillDeploy, row)
		}
	}
}

// decide returns whether a deployment was selected/accepted and whether a
// build was attempted. An attempted failure must not be reported as untouched.
func projectBuildPartition(plan *scanPlanResponse, config map[string][]string, decide func(api.PlanAffectedApp) (bool, bool)) {
	will := make([]api.PlanAffectedApp, 0, len(plan.WillDeploy))
	for _, app := range plan.WillDeploy {
		build, attempted := decide(app)
		if build {
			will = append(will, app)
			continue
		}
		if changes := config[app.Slug]; len(changes) > 0 {
			plan.FeatureHints = append(plan.FeatureHints, api.FeatureHint{
				ID:        featurehints.IDProjectConfigurationOnly,
				Workloads: []string{app.Slug},
				Applied:   app.Slug + ": configuration change without a deployment: " + strings.Join(changes, ", ") + ".",
			})
			continue
		}
		if attempted || app.Action == "create" {
			continue
		}
		app.Action = "noop"
		plan.Unaffected = append(plan.Unaffected, app)
	}
	plan.WillDeploy = will
}
