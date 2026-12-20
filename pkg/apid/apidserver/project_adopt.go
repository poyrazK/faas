package apidserver

// adr: 20261219113705 — slice 3, `deploy --project --adopt`.

import (
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// resolveProjectAdoptions names the selected services that take over the
// caller's standalone apps (with --adopt) or refuses the plan (without).
// A migration and a deploy without a project slug keep the old allocation.
func resolveProjectAdoptions(req *scanPlanRequest, workloads []reposcan.Workload, apps []state.App, accountID, orgID string, slugs map[string]string) ([]projectapps.Adoption, *api.Problem) {
	if req.Migration || req.ProjectSlug == "" {
		return nil, nil
	}
	selected := func(w reposcan.Workload) bool {
		return (len(req.Only) == 0 || workloadMatchesSelectors(req.Only, w)) && !workloadMatchesSelectors(req.Exclude, w)
	}
	adoptions, refused := projectapps.Adoptions(workloads, apps, accountID, orgID, slugs, selected, req.Adopt)
	if len(refused) > 0 {
		return nil, projectapps.AdoptionRequiredProblem(req.ProjectSlug, refused)
	}
	if len(adoptions) == 0 {
		return nil, nil
	}
	services := projectapps.AdoptedServices(adoptions)
	switch {
	case req.SafeRelease != nil:
		return nil, projectapps.AdoptionUnsupportedProblem(services,
			"an atomic release publishes the project's whole membership, which cannot take in moved apps yet; deploy without --atomic, or move them with `gregale project add-app` while the project has no release")
	case !reconcileProductionEnvironment(req.Environment):
		return nil, projectapps.AdoptionUnsupportedProblem(services,
			"apps join a project through its production deploy; deploy production with --adopt first, then the environment")
	}
	return adoptions, nil
}

// adoptProjectApps moves each adopted app into the project under the same
// rules as `project add-app`, before reconcile builds anything.
func (s *server) adoptProjectApps(r *http.Request, acct state.Account, project state.Project, adoptions []projectapps.Adoption) ([]state.App, *api.Problem) {
	if len(adoptions) == 0 {
		return nil, nil
	}
	adder, ok := s.store.(state.ProjectAppAdder)
	if !ok {
		return nil, api.ErrCapacity("moving apps into projects is unavailable")
	}
	moved := make([]state.App, 0, len(adoptions))
	for _, adoption := range adoptions {
		if problem := projectapps.OwnerProblem(adoption.App, project); problem != nil {
			return moved, problem
		}
		app, err := adder.AddAppToProject(r.Context(), state.ProjectAppAddition{
			AccountID: project.AccountID, OrgID: project.OrgID, ProjectID: project.ID, AppID: adoption.App.ID,
			Principal: actorAccount(r, acct).ID,
		})
		if err != nil {
			if problem := projectapps.Problem(err, adoption.App.Slug, project.Slug); problem != nil {
				return moved, problem
			}
			return moved, customerInternalProblem(s.log, "adopt app into project",
				"Gregale could not move "+adoption.App.Slug+" into the project.",
				"Retry the deployment in a moment; if it continues, contact support.", err)
		}
		s.audit.Emit(r.Context(), "project.app.added", &acct.ID, map[string]any{
			"project_id": project.ID, "project": project.Slug, "app_id": app.ID, "app": app.Slug, "source": "deploy_adopt",
		})
		moved = append(moved, app)
	}
	return moved, nil
}

// markAdoptedPartition shows each adoption as "adopt" with the app's ID: it
// is not a new app, so it does not count toward the app quota.
func markAdoptedPartition(partition *affectedPartition, adoptions []projectapps.Adoption) {
	for i, row := range partition.WillDeploy {
		if row.Action != "create" {
			continue
		}
		for _, adoption := range adoptions {
			if adoption.App.Slug == row.Slug {
				partition.WillDeploy[i].Action, partition.WillDeploy[i].ID = api.PlanAffectedActionAdopt, adoption.App.ID
			}
		}
	}
}

// withoutAdoptedApps drops adopted apps from the inventory workload
// admission checks: they are this project's members-to-be, not conflicts.
func withoutAdoptedApps(apps []state.App, adoptions []projectapps.Adoption) []state.App {
	if len(adoptions) == 0 {
		return apps
	}
	return slices.DeleteFunc(slices.Clone(apps), func(app state.App) bool {
		return slices.ContainsFunc(adoptions, func(a projectapps.Adoption) bool { return a.App.ID == app.ID })
	})
}

// withoutAdoptedWorkloads drops adopted services from the app name
// blocklist check: an existing app keeps its name.
func withoutAdoptedWorkloads(workloads []reposcan.Workload, adoptions []projectapps.Adoption) []reposcan.Workload {
	if len(adoptions) == 0 {
		return workloads
	}
	return slices.DeleteFunc(slices.Clone(workloads), func(w reposcan.Workload) bool {
		return slices.ContainsFunc(adoptions, func(a projectapps.Adoption) bool { return a.Service == w.Name })
	})
}

// appendUnbuiltApps adds the adopted apps the deploy does not build yet.
func appendUnbuiltApps(builds, added, adopted []state.App) []state.App {
	for _, app := range adopted {
		has := func(other state.App) bool { return other.ID == app.ID }
		if !slices.ContainsFunc(builds, has) && !slices.ContainsFunc(added, has) {
			builds = append(builds, app)
		}
	}
	return builds
}
