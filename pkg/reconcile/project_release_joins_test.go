package reconcile_test

// adr: 20261219113705 — amendment 4, pending members in atomic releases.

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/serviceadditions"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAtomicReleasePlansPendingMembers(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "release-joins@example.test", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	account, org := owner.Account, owner.PersonalOrg
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, OrgID: org.ID, Slug: "joins-shop"})
	if err != nil {
		t.Fatal(err)
	}
	makeApp := func(slug, projectID string) (state.App, state.ProjectReleaseMember) {
		t.Helper()
		app := state.App{AccountID: account.ID, OrgID: org.ID, ProjectID: projectID, Slug: slug, Type: state.AppTypeApp,
			WorkloadClass: state.WorkloadClassHTTP, RAMMB: 256, CPUMillicores: 500}
		if projectID != "" {
			app.WorkloadName, app.Manifest.RevisionPinTTLSeconds = slug, 3600
		}
		app, err := store.CreateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindTarball})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return app, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: d.ID}
	}
	web, webMember := makeApp("joins-web", project.ID)
	baseline, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800, []state.ProjectReleaseMember{webMember})
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := makeApp("joins-tools", "")
	workload := func(name string) reposcan.Workload {
		return reposcan.Workload{Name: name, Class: reposcan.ClassHTTP, SourceSHA256: "new"}
	}
	plan := func(safe api.ProjectSafeRelease, adopted []state.App, workloads ...reposcan.Workload) ([]state.App, error) {
		t.Helper()
		apps, err := store.AppsForProject(ctx, account.ID, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		safe.PreviousReleaseID, safe.TTLSeconds = baseline.ID, 1800
		return serviceadditions.Plan(ctx, store, account, project, &safe, apps, reposcan.Result{Workloads: workloads}, serviceadditions.PlanSources{Adopted: adopted})
	}
	wantJoined := func(planned []state.App, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(planned, func(a state.App) bool { return a.ID == tools.ID })
		if len(planned) != 2 || i < 0 {
			t.Fatalf("planned = %+v, want web and tools", planned)
		}
		if got := planned[i].Manifest; got.RevisionPinTTLSeconds != 1800 {
			t.Fatalf("joining manifest = %+v, want the release's retention", got)
		}
	}

	// --adopt plans the app before it is moved.
	wantJoined(plan(api.ProjectSafeRelease{}, []state.App{tools}, workload("joins-web"), workload("joins-tools")))
	if _, err := store.AddAppToProject(state.WithManagedProjectAdditions(ctx), state.ProjectAppAddition{AccountID: account.ID, OrgID: org.ID, ProjectID: project.ID, AppID: tools.ID}); err != nil {
		t.Fatal(err)
	}
	// A pending app the source does not name does not block the release.
	planned, err := plan(api.ProjectSafeRelease{}, nil, workload("joins-web"))
	if err != nil || len(planned) != 1 || planned[0].ID != web.ID {
		t.Fatalf("release without the pending app = %+v %v, want only web", planned, err)
	}
	// Naming it joins it.
	wantJoined(plan(api.ProjectSafeRelease{}, nil, workload("joins-web"), workload("joins-tools")))

	scheduled := workload("joins-tools")
	scheduled.Schedules = []reposcan.CronSchedule{{Expression: "0 * * * *", Enabled: true}}
	for name, refused := range map[string]func() ([]state.App, error){
		"add services": func() ([]state.App, error) {
			return plan(api.ProjectSafeRelease{AddServices: true}, nil, workload("joins-web"), workload("joins-tools"))
		},
		"migration": func() ([]state.App, error) {
			return plan(api.ProjectSafeRelease{ReleaseCommand: &api.ProjectReleaseCommand{}}, nil, workload("joins-web"), workload("joins-tools"))
		},
		"progressive": func() ([]state.App, error) {
			return plan(api.ProjectSafeRelease{Verification: &api.ProjectReleaseVerification{Progressive: true}}, nil, workload("joins-web"), workload("joins-tools"))
		},
		"schedule": func() ([]state.App, error) {
			return plan(api.ProjectSafeRelease{}, nil, workload("joins-web"), scheduled)
		},
	} {
		if planned, err := refused(); err == nil {
			t.Errorf("%s: planned %+v, want a refusal", name, planned)
		}
	}
}
