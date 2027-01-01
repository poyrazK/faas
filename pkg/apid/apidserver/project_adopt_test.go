package apidserver_test

// adr: 20261219113705 — slice 3, `deploy --project --adopt`.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectDeployAdoptsStandaloneApp(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "adopt-web", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	source := filesTarGz(t, map[string]string{
		"compose.yaml":   "services:\n  adopt-web:\n    build: ./web\n    ports: [\"8080:8080\"]\n",
		"web/Dockerfile": "FROM scratch\n",
	})

	refused := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": "adopt-shop", "adopt": "false"})
	var problem api.Problem
	_ = json.Unmarshal(refused.Body.Bytes(), &problem)
	if refused.Code != http.StatusConflict || problem.Code != projectapps.CodeAdoptionRequired {
		t.Fatalf("scan without adopt = %d %s, want 409 %s", refused.Code, refused.Body.String(), projectapps.CodeAdoptionRequired)
	}

	scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": "adopt-shop", "adopt": "true"})
	if scan.Code != http.StatusOK {
		t.Fatalf("scan with adopt: %d %s", scan.Code, scan.Body.String())
	}
	var plan api.PlanResponse
	if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.WillDeploy) != 1 || plan.WillDeploy[0] != (api.PlanAffectedApp{Slug: "adopt-web", ID: app.ID, Action: api.PlanAffectedActionAdopt}) {
		t.Fatalf("will deploy = %+v, want adopt-web adopted", plan.WillDeploy)
	}

	apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{"project_slug": "adopt-shop", "plan_token": plan.PlanToken})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body.String())
	}
	var applied api.ApplyResponse
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	project, err := store.ProjectBySlug(t.Context(), acct.ID, "adopt-shop")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := store.AppByID(t.Context(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != project.ID || moved.Slug != "adopt-web" || moved.WorkloadName != "adopt-web" {
		t.Fatalf("app after apply = project %q slug %q workload %q, want project %s", moved.ProjectID, moved.Slug, moved.WorkloadName, project.ID)
	}
	built := false
	for _, b := range applied.Builds {
		built = built || b.Slug == "adopt-web" && b.Error == ""
	}
	if !built {
		t.Fatalf("builds = %+v, want adopt-web built", applied.Builds)
	}
}

// An app in a personal account carries the account's personal organization,
// and a repository without a Compose file is one service named after the
// project (ADR-20261219113705 amendment 5).
func TestProjectDeployAdoptsPersonalAppWithoutCompose(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	personal, err := store.CreateOrg(t.Context(), state.Org{Slug: state.PersonalOrgSlug(acct.ID), Name: "Personal", Personal: true,
		PersonalOwnerAccountID: &acct.ID, Plan: api.PlanPro, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, OrgID: personal.ID, Slug: "solo-web", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	source := filesTarGz(t, map[string]string{"Dockerfile": "FROM scratch\n"})

	refused := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": "solo-web", "adopt": "false"})
	var problem api.Problem
	_ = json.Unmarshal(refused.Body.Bytes(), &problem)
	if refused.Code != http.StatusConflict || problem.Code != projectapps.CodeAdoptionRequired {
		t.Fatalf("scan without adopt = %d %s, want 409 %s", refused.Code, refused.Body.String(), projectapps.CodeAdoptionRequired)
	}
	if fix := "gregale deploy --project --project-slug solo-web --adopt"; len(problem.FixCommands) != 1 || problem.FixCommands[0] != fix {
		t.Fatalf("fix commands = %q, want %q", problem.FixCommands, fix)
	}
	services := filesTarGz(t, map[string]string{"Procfile": "web: node a.js\nworker: node b.js\n", "package.json": "{}"})
	unmatched := localImagesRequest(t, e, "/v1/projects/scan", services, map[string]string{"project_slug": "solo-web", "adopt": "true"})
	problem = api.Problem{}
	_ = json.Unmarshal(unmatched.Body.Bytes(), &problem)
	if unmatched.Code != http.StatusConflict || problem.Code != projectapps.CodeAdoptionUnsupported {
		t.Fatalf("scan with adopt and no service of that name = %d %s, want 409 %s", unmatched.Code, unmatched.Body.String(), projectapps.CodeAdoptionUnsupported)
	}
	scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": "solo-web", "adopt": "true"})
	var plan api.PlanResponse
	if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil || scan.Code != http.StatusOK {
		t.Fatalf("scan with adopt: %d %s, %v", scan.Code, scan.Body.String(), err)
	}
	if len(plan.WillDeploy) != 1 || plan.WillDeploy[0] != (api.PlanAffectedApp{Slug: "solo-web", ID: app.ID, Action: api.PlanAffectedActionAdopt}) {
		t.Fatalf("will deploy = %+v, want solo-web adopted", plan.WillDeploy)
	}
	apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{"project_slug": "solo-web", "plan_token": plan.PlanToken})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body.String())
	}
	project, err := store.ProjectBySlug(t.Context(), acct.ID, "solo-web")
	if err != nil {
		t.Fatal(err)
	}
	apps, err := store.ListApps(t.Context(), acct.ID)
	if err != nil || len(apps) != 1 || apps[0].ID != app.ID || apps[0].ProjectID != project.ID || apps[0].Slug != "solo-web" {
		t.Fatalf("apps after apply = %+v, %v, want only solo-web in project %s", apps, err, project.ID)
	}
}

func TestProjectDeployAdoptByDeployKind(t *testing.T) {
	apps := []state.App{{ID: "1", AccountID: "a", Slug: "web"}}
	workloads := []reposcan.Workload{{Name: "web"}}
	for _, tc := range []struct {
		name        string
		environment string
		repo        string
		safe        *api.ProjectSafeRelease
		adopt       bool
		notSent     bool
		wantCode    string
		wantAdopted bool
	}{
		{name: "production adopts", adopt: true, wantAdopted: true},
		{name: "without adopt refuses", wantCode: projectapps.CodeAdoptionRequired},
		{name: "a client without the field keeps the suffixed name", notSent: true},
		{name: "atomic release", safe: &api.ProjectSafeRelease{}, adopt: true, wantAdopted: true},
		{name: "atomic release adding services", safe: &api.ProjectSafeRelease{AddServices: true}, adopt: true, wantCode: projectapps.CodeAdoptionUnsupported},
		{name: "atomic release with a migration", safe: &api.ProjectSafeRelease{ReleaseCommand: &api.ProjectReleaseCommand{}}, adopt: true, wantCode: projectapps.CodeAdoptionUnsupported},
		{name: "environment", environment: "staging", adopt: true, wantCode: projectapps.CodeAdoptionUnsupported},
		{name: "repository-linked project", repo: "acme/shop", adopt: true, wantAdopted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adopted, problem := apidserver.ResolveProjectAdoptions("shop", tc.environment, tc.repo, tc.safe, tc.adopt, !tc.notSent, workloads, apps, "a")
			if code := adoptProblemCode(problem); code != tc.wantCode {
				t.Fatalf("problem = %+v, want code %q", problem, tc.wantCode)
			}
			if (len(adopted) == 1) != tc.wantAdopted {
				t.Fatalf("adopted = %v, want adopted %v", adopted, tc.wantAdopted)
			}
		})
	}
}

func adoptProblemCode(p *api.Problem) string {
	if p == nil {
		return ""
	}
	return p.Code
}
