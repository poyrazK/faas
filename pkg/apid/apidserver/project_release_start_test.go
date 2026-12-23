package apidserver_test

// adr: 20261223170000 — a project's first production release.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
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
	if got := planned("?replace_production_values=true"); !got.Ready || !slices.Equal(got.Apps[0].ReplacedVariables, []string{"MODE"}) {
		t.Fatalf("replacing plan = %+v", got)
	}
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
	if code, problem := start(planned(""), &started); code != http.StatusCreated {
		t.Fatalf("start = %d %s", code, problem)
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
	if got := blockers(planned("")); !slices.Equal(got, []string{"already_started"}) {
		t.Fatalf("blockers after the start = %v", got)
	}
}
