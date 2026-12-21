package apidserver

import (
	"context"
	"errors"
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
func (s *server) projectBuildConfigurations(ctx context.Context, acct state.Account, req scanPlanRequest, plan *scanPlanResponse, workloads []reposcan.Workload, apps []state.App, bindings map[string][]string) (map[string][]string, error) {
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
		changes := append([]string(nil), bindings[app.Slug]...)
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
	changed, err := s.projectPreviewBuildTargets(ctx, acct, project.ID, selected, changed, noTriggers, crons)
	if err != nil {
		return err
	}

	buildIDs := make(map[string]bool, len(changed))
	for _, app := range changed {
		buildIDs[app.ID] = true
	}
	projectBuildPartition(plan, config, func(app api.PlanAffectedApp) (bool, bool) {
		// An adopted app is not a member yet, so the source diff never
		// sees it; the apply always builds it.
		return app.Action == "create" || app.Action == api.PlanAffectedActionAdopt || buildIDs[app.ID], false
	})
	plan.FeatureHints = append(plan.FeatureHints, api.FeatureHint{
		ID:      featurehints.IDProjectApplyOnlySecrets,
		Applied: "This preview does not include configuration supplied only at apply time. An apply with a project secrets bundle can create deployments for selected services even if their source is unchanged.",
	})
	return nil
}

// projectPreviewBuildTargets adds recovery and cron-driven deploys to the
// source diff. On PostgreSQL one read serves healthy cron-free workloads;
// only cron-active apps need the full cron planner.
func (s *server) projectPreviewBuildTargets(ctx context.Context, acct state.Account, projectID string, selected, changed []state.App, noTriggers bool, crons []planCron) ([]state.App, error) {
	reader, ok := s.store.(state.ProjectPreviewReader)
	if !ok {
		recovery, err := productionAppsWithoutRelease(ctx, s.store, selected, nil, changed)
		if err != nil {
			return nil, err
		}
		changed = append(changed, recovery...)
		if !noTriggers {
			changed, _ = s.planProjectDeploymentCrons(ctx, acct, selected, nil, changed, crons)
		}
		return changed, nil
	}
	queued := make(map[string]bool, len(changed))
	for _, app := range changed {
		queued[app.ID] = true
	}
	ids := make([]string, 0, len(selected))
	for _, app := range selected {
		if !queued[app.ID] {
			ids = append(ids, app.ID)
		}
	}
	if len(ids) == 0 {
		return changed, nil
	}
	states, err := reader.ReadProductionProjectPreview(ctx, projectID, ids, !noTriggers)
	if err != nil {
		return nil, err
	}
	desired := make(map[string]bool, len(crons))
	for _, cron := range crons {
		desired[strings.ToLower(cron.WorkloadName)] = true
	}
	var cronApps []state.App
	for _, app := range selected {
		if queued[app.ID] {
			continue
		}
		current, ok := states[app.ID]
		if !ok {
			return nil, errors.New("a selected app changed while reading the preview")
		}
		if projectPreviewNeedsRecovery(current) {
			changed = append(changed, app)
			continue
		}
		if !noTriggers && (current.HasHTTPCrons || current.HasPreparedCron || desired[strings.ToLower(app.WorkloadName)]) {
			cronApps = append(cronApps, app)
		}
	}
	if len(cronApps) > 0 {
		changed, _ = s.planProjectDeploymentCrons(ctx, acct, cronApps, nil, changed, crons)
	}
	return changed, nil
}

func projectPreviewNeedsRecovery(current state.ProjectPreviewState) bool {
	if current.LiveID == "" {
		return current.LatestID == "" || current.LatestStatus.IsTerminal()
	}
	return current.LatestID != "" && current.LatestID != current.LiveID &&
		current.LatestStatus == state.DeployFailed && sameDeploymentScope(current.LatestScope, state.DefaultEnvScope)
}

// projectBindingNotes conservatively identifies app targets whose bindings
// apply will reconcile. Existing bindings can be reused, so do not promise
// a new resource or credential change.
func projectBindingNotes(workloads []reposcan.Workload, postgres []resolvedManagedPostgresBinding, buckets []resolvedManifestBucket, composePostgres map[string]composePostgresProvision, composeRedis map[string]composeRedisProvision) map[string][]string {
	notes := make(map[string][]string)
	add := func(slug, note string) {
		if slug != "" && !slices.Contains(notes[slug], note) {
			notes[slug] = append(notes[slug], note)
		}
	}
	slugs := make(map[string]string, len(workloads))
	for _, w := range workloads {
		slugs[w.Name] = reconcile.AppSlug(w)
	}
	for _, b := range postgres {
		add(b.appSlug, "managed PostgreSQL binding reconciliation")
	}
	for _, b := range buckets {
		add(b.appSlug, "bucket binding reconciliation")
	}
	for _, service := range composePostgres {
		for _, b := range service.bindings {
			add(slugs[b.Workload], "managed PostgreSQL binding reconciliation")
		}
	}
	for _, service := range composeRedis {
		for _, b := range service.bindings {
			add(slugs[b.Workload], "managed cache binding reconciliation")
		}
	}
	for _, changes := range notes {
		slices.Sort(changes)
	}
	return notes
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
				Applied:   app.Slug + ": configuration to reconcile without a deployment: " + strings.Join(changes, ", ") + ".",
			})
			continue
		}
		if attempted || app.Action == "create" || app.Action == api.PlanAffectedActionAdopt {
			continue
		}
		app.Action = "noop"
		plan.Unaffected = append(plan.Unaffected, app)
	}
	plan.WillDeploy = will
}
