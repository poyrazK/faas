package apidserver_test

// adr: 20261231200000

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCreateProjectWithoutDeploy(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	create := func(path, slug string, headers map[string]string) (int, map[string]any) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, path, api.CreateProjectRequest{Slug: slug}, headers)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}
	code, body := create("/v1/projects/create", "my-site", nil)
	if workloads, _ := body["workloads"].([]any); code != http.StatusCreated || body["slug"] != "my-site" || len(workloads) != 0 {
		t.Fatalf("create = %d %v", code, body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/projects/my-site/environments/production", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("production environment = %d %s", rec.Code, rec.Body)
	}
	if code, body := create("/v1/projects/create", "my-site", nil); code != http.StatusConflict || body["code"] != "project_exists" {
		t.Fatalf("second create = %d %v; want 409 project_exists", code, body)
	}
	for _, slug := range []string{"", "My-Site", "-a", "a_b"} {
		if code, _ := create("/v1/projects/create", slug, nil); code != http.StatusBadRequest {
			t.Errorf("slug %q = %d; want 400", slug, code)
		}
	}

	store := *e.Store()
	org, err := store.CreateOrg(t.Context(), state.Org{Slug: "site-co", Name: "Site Co", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), org.ID, (*e.Acct()).ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	_, developer := sharedAppMember(t, store, org, state.OrgRoleDeveloper, api.ScopesAdminOnly)
	_, viewer := sharedAppMember(t, store, org, state.OrgRoleViewer, api.ScopesAdminOnly)
	if code, body := create("/v1/orgs/site-co/projects/create", "company-site", viewer); code != http.StatusForbidden {
		t.Fatalf("viewer create = %d %v; want 403", code, body)
	}
	if code, body := create("/v1/orgs/site-co/projects/create", "company-site", developer); code != http.StatusCreated {
		t.Fatalf("developer create = %d %v; want 201", code, body)
	}
	if p, err := store.ProjectByOrgSlug(t.Context(), org.ID, "company-site"); err != nil || p.OrgID != org.ID {
		t.Fatalf("company project = %+v %v; want it in the organization", p, err)
	}
}

func TestCreateProjectLimit(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	existing, err := store.ListProjectsForAccount(t.Context(), acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(existing); i < api.ProjectsMaxPerAccount; i++ {
		if _, err := store.CreateProject(t.Context(), state.Project{AccountID: acct.ID, Slug: "p-" + string(rune('a'+i%26)) + "-" + string(rune('a'+i/26%26))}); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.Do(t, http.MethodPost, "/v1/projects/create", api.CreateProjectRequest{Slug: "one-more"}, nil)
	var problem api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != http.StatusConflict || problem.Code != "project_limit" ||
		problem.Limit == nil || *problem.Limit != api.ProjectsMaxPerAccount {
		t.Fatalf("create past the limit = %d %s", rec.Code, rec.Body)
	}
}

// A project created empty takes the repository of its first deploy; one with
// a repository or an app keeps what it has.
func TestFirstDeployBindsRepositoryToEmptyProject(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	project := func(slug, repo string, install int64) state.Project {
		t.Helper()
		p, err := store.CreateProject(t.Context(), state.Project{AccountID: acct.ID, Slug: slug, RepoFullName: repo, InstallID: install, ProductionBranch: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	deploy := func(into state.Project, repo string) (state.Project, *api.Problem) {
		return apidserver.BindFirstDeployRepositoryForTest(*e.S(), t.Context(), into, state.Project{RepoFullName: repo, InstallID: 42, ProductionBranch: "release"})
	}
	empty := project("empty", "", 0)
	if got, problem := deploy(empty, ""); problem != nil || got.RepoFullName != "" {
		t.Fatalf("deploy without a repository = %+v %v", got, problem)
	}
	got, problem := deploy(empty, "acme/site")
	if problem != nil || got.RepoFullName != "acme/site" || got.InstallID != 42 || got.ProductionBranch != "release" {
		t.Fatalf("first deploy = %+v %v; want the repository", got, problem)
	}
	if stored, err := store.ProjectByID(t.Context(), empty.ID); err != nil || stored.RepoFullName != "acme/site" {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	if got, problem := deploy(got, "acme/other"); problem != nil || got.RepoFullName != "acme/site" {
		t.Fatalf("later deploy = %+v %v; want the first repository kept", got, problem)
	}
	if _, problem := deploy(project("second", "", 0), "acme/site"); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("repository of another project = %+v; want 409", problem)
	}
	used := project("used", "", 0)
	if _, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, ProjectID: used.ID, Slug: "used-web"}); err != nil {
		t.Fatal(err)
	}
	if got, problem := deploy(used, "acme/used"); problem != nil || got.RepoFullName != "" {
		t.Fatalf("project with an app = %+v %v; want it unchanged", got, problem)
	}
}
