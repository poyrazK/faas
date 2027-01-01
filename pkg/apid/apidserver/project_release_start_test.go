package apidserver_test

// adr: 20261223170000 — a project's first production release.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseStart(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, srv := *e.Store(), *e.Acct(), *e.S()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "first-shop"})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: project.OrgID, ProjectID: project.ID, Slug: "first-api", WorkloadName: "first-api", Type: state.AppTypeApp, RAMMB: 256})
	must(err)
	source, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)})
	must(err)
	must(store.SetDeploymentRootfs(ctx, source.ID, "/srv/first.ext4", "rootfs/first", 4096))
	must(store.MarkDeploymentLive(ctx, source.ID))
	must(store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "default", "MODE", "live"))

	const path = "/v1/projects/first-shop/environments/production/release-sets"
	call := func(method, path string, body, out any) (int, string) {
		t.Helper()
		rec := e.Do(t, method, path, body, nil)
		var problem api.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &problem)
		if out != nil && rec.Code < 300 {
			must(json.Unmarshal(rec.Body.Bytes(), out))
		}
		return rec.Code, problem.Code + " " + problem.Detail
	}
	startAs := func(key string, body any) int {
		t.Helper()
		return e.DoAs(t, http.MethodPost, path+"/start", body, nil, key).Code
	}
	planned := func(query string) api.ProjectReleaseStartPlan {
		t.Helper()
		var plan api.ProjectReleaseStartPlan
		if code, problem := call(http.MethodGet, path+"/start"+query, nil, &plan); code != http.StatusOK {
			t.Fatalf("plan = %d %s", code, problem)
		}
		return plan
	}
	blockers := func(plan api.ProjectReleaseStartPlan) (codes []string) {
		for _, b := range plan.Blockers {
			codes = append(codes, b.Code)
		}
		return codes
	}
	start := func(plan api.ProjectReleaseStartPlan, out any) (int, string) {
		t.Helper()
		return call(http.MethodPost, path+"/start", api.StartProjectReleaseRequest{PlanHash: plan.PlanHash}, out)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if code, problem := call(method, path+"/start", api.StartProjectReleaseRequest{}, nil); code != http.StatusConflict || !strings.HasPrefix(problem, api.CodeProjectReleaseStartNotEnabled) {
			t.Fatalf("%s with the switch off = %d %s", method, code, problem)
		}
	}
	// Publishing the running deployment directly names the way out, once there
	// is one.
	publishDefault := func(wantCommand bool) {
		t.Helper()
		code, problem := call(http.MethodPost, path, map[string]any{"ttl_seconds": 60, "deployments": map[string]string{app.Slug: source.ID}}, nil)
		if code != http.StatusConflict || !strings.Contains(problem, "was not made for a production release") || strings.Contains(problem, "release-sets start") != wantCommand {
			t.Fatalf("publish a default deployment = %d %s", code, problem)
		}
	}
	publishDefault(false)
	*srv.RuntimeConfig() = apidserver.NewRuntimeConfigManager(nil)
	srv.SetRuntimeValueForTest(t, apidserver.RuntimeConfigProjectReleaseStart, json.RawMessage(`true`))
	publishDefault(true)

	plan := planned("")
	if got := blockers(plan); plan.Ready || !slices.Equal(got, []string{"retention_required"}) {
		t.Fatalf("blockers without a pin window = %v", got)
	}
	if code, problem := start(plan, nil); code != http.StatusConflict || !strings.HasPrefix(problem, api.CodeProjectReleaseStartBlocked) {
		t.Fatalf("start with a blocker = %d %s", code, problem)
	}
	app.Manifest.RevisionPinTTLSeconds = 3600
	_, err = store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &app.Manifest})
	must(err)
	must(store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "production", "MODE", "old"))
	if got := blockers(planned("")); !slices.Equal(got, []string{"production_values_differ"}) {
		t.Fatalf("blockers with another production value = %v", got)
	}
	replacing := planned("?replace_production_values=true")
	if !replacing.Ready || !slices.Equal(replacing.Apps[0].ReplacedVariables, []string{"MODE"}) {
		t.Fatalf("replacing plan = %+v", replacing)
	}
	replace := api.StartProjectReleaseRequest{PlanHash: replacing.PlanHash, ReplaceProductionValues: true}
	// Replacing deletes values: a deploy key alone may not.
	deployKey, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, acct.ID, hash, "deploy-only", []string{api.ScopeAppsRead, api.ScopeDeployWrite})
	must(err)
	if code := startAs(deployKey, replace); code != http.StatusForbidden {
		t.Fatalf("replace with a deploy key = %d", code)
	}
	// A confirmation without replace does not allow replacing.
	if code, problem := call(http.MethodPost, path+"/start", api.StartProjectReleaseRequest{PlanHash: planned("").PlanHash, ReplaceProductionValues: true}, nil); code != http.StatusConflict {
		t.Fatalf("replace with a plan that did not show it = %d %s", code, problem)
	}
	// Approvals cannot wait inside a start.
	_, err = store.SetReleaseApprovalPolicy(ctx, state.ReleaseApprovalPolicy{AppID: app.ID, AccountID: acct.ID, RequiredApprovals: 1, Approvers: api.ReleaseApproversAdmin, AfterStage: 1, TimeoutMinutes: 60}, time.Now())
	must(err)
	if got := blockers(planned("?replace_production_values=true")); !slices.Equal(got, []string{"approval_required"}) {
		t.Fatalf("blockers with an approval policy = %v", got)
	}
	_, err = store.DeleteReleaseApprovalPolicy(ctx, app.ID)
	must(err)
	must(store.DeleteAppEnvInScope(ctx, acct.ID, app.ID, "production", "MODE"))

	plan = planned("")
	if !plan.Ready || plan.TTLSeconds != 3600 || len(plan.Apps) != 1 || plan.Apps[0].DeploymentID != source.ID || !plan.Apps[0].Checked {
		t.Fatalf("plan = %+v", plan)
	}
	if code, _ := start(api.ProjectReleaseStartPlan{PlanHash: "other"}, nil); code != http.StatusConflict {
		t.Fatalf("start with another hash = %d", code)
	}
	copies := func() (live, all int) {
		t.Helper()
		deployments, err := store.ListDeploymentsForApp(ctx, app.ID, 0, 0)
		must(err)
		for _, d := range deployments {
			if d.Scope == "production" {
				all++
				if d.Status == state.DeployLive {
					live++
				}
			}
		}
		return live, all
	}
	productionValue := func() string {
		t.Helper()
		values, err := store.ListAppEnvInScope(ctx, acct.ID, app.ID, "production")
		must(err)
		for _, v := range values {
			if v.Key == "MODE" {
				return v.Value
			}
		}
		return ""
	}

	// Production changes while the copy is checked: the start stops and
	// removes its copy and values.
	srv.SetReleaseStartProbes(t, func(string) routeprobe.Outcome {
		must(store.UpsertAppEnvInScope(context.WithoutCancel(ctx), acct.ID, app.ID, "default", "MODE", "changed"))
		return routeprobe.Success
	})
	if code, problem := start(plan, nil); code != http.StatusConflict || !strings.Contains(problem, "after the plan") {
		t.Fatalf("start during a change = %d %s", code, problem)
	}
	if live, all := copies(); live != 0 || all != 1 || productionValue() != "" {
		t.Fatalf("a failed start left %d of %d copies live and MODE=%q", live, all, productionValue())
	}
	if d, err := store.DeploymentByID(ctx, source.ID); err != nil || d.Status != state.DeployLive || d.TrafficPercent != 100 {
		t.Fatalf("a failed start changed the running deployment: %+v %v", d, err)
	}

	srv.SetReleaseStartProbes(t, func(string) routeprobe.Outcome { return routeprobe.Success })
	var started api.StartProjectReleaseResponse
	// The release starts while a value write is in flight: the write must not
	// report success, because no deployment reads default any more.
	inFlight := httptest.NewRequest(http.MethodPut, "/v1/apps/first-api/env/MODE", nil)
	inFlight.SetPathValue("slug", app.Slug)
	answer := httptest.NewRecorder()
	srv.DuringReleaseStart(answer, inFlight, acct, func(w http.ResponseWriter) {
		if code, problem := start(planned(""), &started); code != http.StatusCreated {
			t.Fatalf("start = %d %s", code, problem)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if answer.Code != http.StatusConflict {
		t.Fatalf("a write overtaken by the start = %d %s", answer.Code, answer.Body.String())
	}
	release, err := store.ActiveProjectReleaseSet(ctx, acct.ID, project.ID, "production")
	must(err)
	if release.ID != started.Release.ID || len(release.Members) != 1 {
		t.Fatalf("active release = %+v, response %+v", release, started.Release)
	}
	served, err := store.DeploymentByID(ctx, release.Members[0].DeploymentID)
	must(err)
	if served.ID == source.ID || served.Scope != "production" || served.ImageDigest != source.ImageDigest || served.RootfsKey != "rootfs/first" || productionValue() != "changed" {
		t.Fatalf("released copy = %+v, MODE=%q", served, productionValue())
	}

	// A value saved without a scope now reaches the release's deployments.
	if code, problem := call(http.MethodPut, "/v1/apps/first-api/env/MODE", map[string]string{"value": "after"}, nil); code >= 300 {
		t.Fatalf("save a value = %d %s", code, problem)
	}
	if got := productionValue(); got != "after" {
		t.Fatalf("a value saved without a scope: production MODE = %q", got)
	}
	// Batches, config history and rollback follow the same rule.
	rec := e.Do(t, http.MethodGet, "/v1/apps/first-api/config/revisions", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scope":"production"`) {
		t.Fatalf("config history without a scope = %d %s", rec.Code, rec.Body.String())
	}
	if got := blockers(planned("")); !slices.Equal(got, []string{"already_started"}) {
		t.Fatalf("blockers after the start = %v", got)
	}
}

// A developer may not start releases in a protected production, and the
// refusal comes before any production value is replaced.
func TestProjectReleaseStartProtectedEnvironment(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, srv := *e.Store(), *e.Acct(), *e.S()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	*srv.RuntimeConfig() = apidserver.NewRuntimeConfigManager(nil)
	srv.EnablePlatformFlagForAll(platformflags.ProtectedEnvironmentApprovals)
	srv.SetRuntimeValueForTest(t, apidserver.RuntimeConfigProjectReleaseStart, json.RawMessage(`true`))
	srv.SetReleaseStartProbes(t, func(string) routeprobe.Outcome { return routeprobe.Success })
	org := apidserver.SeedSharedOrgWithOwner(t, e, "release-team", "Release Team", api.PlanPro)
	_, developer := sharedAppMember(t, store, org, state.OrgRoleDeveloper, api.ScopesAdminOnly)
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: "team-shop"})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "team-shop-api", WorkloadName: "team-shop-api",
		Type: state.AppTypeApp, RAMMB: 256, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	must(err)
	source, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)})
	must(err)
	must(store.SetDeploymentRootfs(ctx, source.ID, "/srv/first.ext4", "rootfs/first", 4096))
	must(store.MarkDeploymentLive(ctx, source.ID))
	must(store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "default", "MODE", "live"))
	must(store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "production", "MODE", "old"))
	_, err = store.UpdateProjectEnvironmentProtection(ctx, acct.ID, project.ID, "production", true)
	must(err)

	const sets = "/v1/orgs/release-team/projects/team-shop/environments/production/release-sets"
	const path = sets + "/start"
	var plan api.ProjectReleaseStartPlan
	rec := e.Do(t, http.MethodGet, sets+"/verification-runs", nil, developer)
	if strings.Contains(rec.Body.String(), "release must be a UUID") {
		t.Fatalf("verification runs were read as a release: %d %s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodGet, path+"?replace_production_values=true", nil, developer)
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil || rec.Code != http.StatusOK || !plan.Ready {
		t.Fatalf("plan = %d %s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodPost, path, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash, ReplaceProductionValues: true}, developer)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeProjectEnvironmentApprovalRequired) {
		t.Fatalf("a developer's start in a protected environment = %d %s", rec.Code, rec.Body)
	}
	values, err := store.ListAppEnvInScope(ctx, acct.ID, app.ID, "production")
	if err != nil || len(values) != 1 || values[0].Value != "old" {
		t.Fatalf("a refused start changed production values: %+v %v", values, err)
	}
	// The owner may start it, through the organization's path.
	rec = e.Do(t, http.MethodPost, path, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash, ReplaceProductionValues: true}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("the owner's start = %d %s", rec.Code, rec.Body)
	}
}

// An app bound to a managed database gets its own production login on the
// same database; a failed start removes it again.
func TestProjectReleaseStartMovesPostgresBindings(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, srv := *e.Store(), *e.Acct(), *e.S()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	*srv.RuntimeConfig() = apidserver.NewRuntimeConfigManager(nil)
	srv.SetRuntimeValueForTest(t, apidserver.RuntimeConfigProjectReleaseStart, json.RawMessage(`true`))
	databases := srv.AttachReleaseStartPostgres(t)
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "db-shop"})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: project.OrgID, ProjectID: project.ID, Slug: "db-shop-api", WorkloadName: "db-shop-api",
		Type: state.AppTypeApp, RAMMB: 256, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	must(err)
	source, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)})
	must(err)
	must(store.SetDeploymentRootfs(ctx, source.ID, "/srv/first.ext4", "rootfs/first", 4096))
	must(store.MarkDeploymentLive(ctx, source.ID))
	database, err := (*srv.ManagedPostgres()).Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "orders", Spec: managedpostgres.Spec{
		Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: 1 << 30}})
	must(err)
	bind := func(key, access string) *httptest.ResponseRecorder {
		t.Helper()
		return e.Do(t, http.MethodPost, "/v1/postgres/databases/"+database.ID+"/bindings", api.CreateManagedPostgresBindingRequest{AppID: app.ID, EnvironmentKey: key, Access: access}, nil)
	}
	for key, access := range map[string]string{"DATABASE_URL": "read_write", "MIGRATION_URL": "migration"} {
		if rec := bind(key, access); rec.Code != http.StatusCreated {
			t.Fatalf("bind %s = %d %s", key, rec.Code, rec.Body)
		}
	}
	// live returns KEY/access/scope of the database's bindings.
	live := func() (out []string) {
		t.Helper()
		bindings, err := databases.ListBindings(ctx, acct.ID, database.ID)
		must(err)
		for _, b := range bindings {
			if b.State != managedpostgres.BindingStateDeleted {
				out = append(out, b.EnvironmentKey+"/"+string(b.Access)+"/"+b.Scope+"/"+string(b.State))
			}
		}
		slices.Sort(out)
		return out
	}
	before := []string{"DATABASE_URL/read_write/default/ready", "MIGRATION_URL/migration/default/ready"}
	if got := live(); !slices.Equal(got, before) {
		t.Fatalf("bindings = %v", got)
	}

	const path = "/v1/projects/db-shop/environments/production/release-sets/start"
	planned := func() (plan api.ProjectReleaseStartPlan) {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil || rec.Code != http.StatusOK || !plan.Ready {
			t.Fatalf("plan = %d %s", rec.Code, rec.Body)
		}
		return plan
	}
	plan := planned()
	if got := plan.Apps[0]; !slices.Equal(got.PostgresBindings, []string{"DATABASE_URL", "MIGRATION_URL"}) || len(got.Secrets) != 0 {
		t.Fatalf("planned app = %+v", got)
	}
	start := func(outcome func(string) routeprobe.Outcome) *httptest.ResponseRecorder {
		t.Helper()
		srv.SetReleaseStartProbes(t, outcome)
		return e.Do(t, http.MethodPost, path, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash}, nil)
	}
	// The start fails after the logins exist: they are deleted again.
	rec := start(func(string) routeprobe.Outcome {
		if got := live(); len(got) != 4 {
			t.Errorf("bindings while the copy is checked = %v", got)
		}
		must(store.UpsertAppEnvInScope(context.WithoutCancel(ctx), acct.ID, app.ID, "default", "MODE", "changed"))
		return routeprobe.Success
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("start during a change = %d %s", rec.Code, rec.Body)
	}
	if got := live(); !slices.Equal(got, before) {
		t.Fatalf("bindings after a failed start = %v", got)
	}

	plan = planned()
	if rec := start(func(string) routeprobe.Outcome { return routeprobe.Success }); rec.Code != http.StatusCreated {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	want := []string{"DATABASE_URL/read_write/default/ready", "DATABASE_URL/read_write/production/ready",
		"MIGRATION_URL/migration/default/ready", "MIGRATION_URL/migration/production/ready"}
	if got := live(); !slices.Equal(got, want) {
		t.Fatalf("bindings after the start = %v, want %v", got, want)
	}
	secrets, err := store.ListAppSecretsInScope(ctx, acct.ID, app.ID, "production")
	if err != nil || len(secrets) != 2 || secrets[0].ManagedPostgresBindingID == "" || secrets[0].ManagedPostgresDatabaseID != database.ID {
		t.Fatalf("production secrets = %+v %v", secrets, err)
	}
}
