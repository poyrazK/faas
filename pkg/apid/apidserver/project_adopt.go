package apidserver

// adr: 20261219113705 — slice 3, `deploy --project --adopt`.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/apid/serviceadditions"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// resolveProjectAdoptions names the selected services that take over the
// caller's standalone apps (with --adopt) or refuses the plan (without, from
// a client that sent the adopt field). A migration, a deploy without a
// project slug and a client that cannot ask to adopt keep the old
// allocation, a suffixed name.
func resolveProjectAdoptions(req *scanPlanRequest, workloads []reposcan.Workload, apps []state.App, accountID, orgID string, slugs map[string]string) ([]projectapps.Adoption, *api.Problem) {
	if req.Migration || req.ProjectSlug == "" || !req.Adopt && !req.AdoptSet {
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
	case serviceadditions.JoinsUnsupported(req.SafeRelease) != "":
		return nil, projectapps.AdoptionUnsupportedProblem(services,
			serviceadditions.JoinsUnsupported(req.SafeRelease)+"; adopt the apps first with a plain deploy or --atomic")
	case !reconcileProductionEnvironment(req.Environment):
		return nil, projectapps.AdoptionUnsupportedProblem(services,
			"apps join a project through its production deploy; deploy production with --adopt first, then the environment")
	}
	return adoptions, nil
}

// checkProjectAdoptions refuses in the plan what the apply's move would
// refuse: the caller's permission, and every store check, run as a dry run
// (the project's own checks only once it exists).
func (s *server) checkProjectAdoptions(r *http.Request, acct state.Account, projectID, projectSlug, repo string, adoptions []projectapps.Adoption) *api.Problem {
	if len(adoptions) == 0 {
		return nil
	}
	if problem := s.authorizeProjectAdoption(r, acct); problem != nil {
		return problem
	}
	// The dry run checks an existing project. One this deploy creates linked
	// to a repository is managed from the start.
	if projectID == "" && repo != "" && !s.runtimeBool(runtimeConfigProjectAddAppManaged, false) {
		return projectapps.Problem(state.ErrProjectAppManaged, adoptions[0].App.Slug, projectSlug)
	}
	adder, ok := s.store.(state.ProjectAppAdder)
	if !ok {
		return api.ErrCapacity("moving apps into projects is unavailable")
	}
	_, err := adder.AddAppsToProject(s.managedProjectContext(r.Context()), projectAdditions(r, acct, state.Project{ID: projectID, AccountID: acct.ID, OrgID: projectaccess.OrganizationID(r.Context())}, adoptions), true)
	return s.adoptionProblem(err, adoptions, projectSlug)
}

// authorizeProjectAdoption requires what `project add-app` requires: a
// verified email and, in a company project, the role that configures it.
func (s *server) authorizeProjectAdoption(r *http.Request, acct state.Account) *api.Problem {
	if !actorAccount(r, acct).EmailVerified() {
		return api.ErrEmailVerificationRequired()
	}
	if _, shared := projectaccess.From(r.Context()); shared {
		return authz.AuthorizeOrgAction(r.Context(), authz.OrgActionConfigureProject, loadOrgAuditFrom(s.audit))
	}
	return nil
}

func projectAdditions(r *http.Request, acct state.Account, project state.Project, adoptions []projectapps.Adoption) []state.ProjectAppAddition {
	adds := make([]state.ProjectAppAddition, 0, len(adoptions))
	for _, adoption := range adoptions {
		adds = append(adds, state.ProjectAppAddition{
			AccountID: project.AccountID, OrgID: project.OrgID, ProjectID: project.ID, AppID: adoption.App.ID,
			Principal: actorAccount(r, acct).ID,
		})
	}
	return adds
}

// adoptionProblem maps a refused batch to the refused app's problem.
func (s *server) adoptionProblem(err error, adoptions []projectapps.Adoption, projectSlug string) *api.Problem {
	if err == nil {
		return nil
	}
	app := ""
	var refused *state.ProjectAppAdditionError
	if errors.As(err, &refused) {
		for _, adoption := range adoptions {
			if adoption.App.ID == refused.AppID {
				app = adoption.App.Slug
			}
		}
	}
	if problem := projectapps.Problem(err, app, projectSlug); problem != nil {
		return problem
	}
	return customerInternalProblem(s.log, "adopt apps into project",
		"Gregale could not move the adopted apps into the project.",
		"Retry the deployment in a moment; if it continues, contact support.", err)
}

// adoptProjectApps moves every adopted app into the project, or none, under
// the same rules as `project add-app`, before reconcile builds anything.
func (s *server) adoptProjectApps(r *http.Request, acct state.Account, project state.Project, adoptions []projectapps.Adoption) ([]state.App, *api.Problem) {
	if len(adoptions) == 0 {
		return nil, nil
	}
	if problem := s.authorizeProjectAdoption(r, acct); problem != nil {
		return nil, problem
	}
	for _, adoption := range adoptions {
		if problem := projectapps.OwnerProblem(adoption.App, project); problem != nil {
			return nil, problem
		}
	}
	adder, ok := s.store.(state.ProjectAppAdder)
	if !ok {
		return nil, api.ErrCapacity("moving apps into projects is unavailable")
	}
	moved, err := adder.AddAppsToProject(s.managedProjectContext(r.Context()), projectAdditions(r, acct, project, adoptions), false)
	if problem := s.adoptionProblem(err, adoptions, project.Slug); problem != nil {
		return nil, problem
	}
	for _, app := range moved {
		s.audit.Emit(r.Context(), "project.app.added", &acct.ID, map[string]any{
			"project_id": project.ID, "project": project.Slug, "app_id": app.ID, "app": app.Slug, "source": "deploy_adopt",
		})
	}
	return moved, nil
}

// joinSafeProjectRelease moves the adopted apps into the project and gives
// every pending member the atomic release names the settings it is built
// with. The apps keep serving their old deployment until the release
// activates, and again if it rolls back; they stay in the project either way
// (ADR-20261219113705 amendment 4).
func (s *server) joinSafeProjectRelease(r *http.Request, acct state.Account, req *scanPlanRequest, scan reposcan.Result, adoptions []projectapps.Adoption) *api.Problem {
	if serviceadditions.JoinsUnsupported(req.SafeRelease) != "" {
		return nil
	}
	project, err := s.store.ProjectBySlug(r.Context(), acct.ID, req.ProjectSlug)
	if err != nil {
		return api.ErrValidation("safe deploy project changed")
	}
	if _, problem := s.adoptProjectApps(r, acct, project, adoptions); problem != nil {
		return problem
	}
	apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
	if err != nil {
		return api.ErrCapacity("safe deploy workloads could not be read")
	}
	joining, _, err := serviceadditions.Joins(r.Context(), s.store, project, req.SafeRelease, apps, scan, nil)
	if err != nil {
		return api.ErrValidation(err.Error())
	}
	// A marked app the active release already includes, and this source names,
	// now belongs to the source.
	named := map[string]bool{}
	for _, w := range scan.Workloads {
		named[w.Name] = true
	}
	for _, app := range apps {
		if _, joins := joining[app.ID]; !joins && named[app.WorkloadName] && app.Manifest.AddedToProject {
			app.Manifest.AddedToProject = false
			joining[app.ID] = app
		}
	}
	for id, app := range joining {
		if _, err := s.store.UpdateApp(r.Context(), id, state.UpdateAppParams{
			RootDir: &app.RootDir, WorkloadClass: &app.WorkloadClass, StartCommand: &app.StartCommand, Manifest: &app.Manifest,
			RAMMB: &app.RAMMB, CPUMillicores: &app.CPUMillicores, MaxConcurrency: &app.MaxConcurrency,
		}); err != nil {
			return customerInternalProblem(s.log, "apply settings to joining app",
				fmt.Sprintf("Gregale could not apply the project's settings to app %s.", app.Slug),
				"Retry the deployment in a moment; if it continues, contact support.", err)
		}
	}
	return nil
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

// appendUnbuiltAdoptedApps adds the adopted apps the deploy does not build
// yet, as reconcile left them: it may have changed their build settings.
func (s *server) appendUnbuiltAdoptedApps(ctx context.Context, builds, added, adopted []state.App) ([]state.App, error) {
	for _, app := range adopted {
		has := func(other state.App) bool { return other.ID == app.ID }
		if slices.ContainsFunc(builds, has) || slices.ContainsFunc(added, has) {
			continue
		}
		current, err := s.store.AppByID(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		builds = append(builds, current)
	}
	return builds, nil
}

// managedProjectContext lets the store add apps to a managed project (one
// linked to a repository or with an active release set) as pending members
// while project_add_app_managed_enabled is on (ADR-20261219113705
// amendment 3). Off, the store refuses them as before, so an older apid
// never meets a pending member it cannot handle.
func (s *server) managedProjectContext(ctx context.Context) context.Context {
	if !s.runtimeBool(runtimeConfigProjectAddAppManaged, false) {
		return ctx
	}
	return state.WithManagedProjectAdditions(ctx)
}
