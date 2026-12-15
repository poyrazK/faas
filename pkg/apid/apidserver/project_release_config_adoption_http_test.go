package apidserver_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261021101117: release diffs report current runtime evidence from
// matching wakes on the active graph, including mixed and unknown adoption.
func TestProjectReleaseTimelineShowsRuntimeConfigAdoption(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "config-adoption"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "checkout", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:config-adoption"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(document string) {
		t.Helper()
		values, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(document))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: "production", Values: values, ConfigHash: hash,
		}); err != nil {
			t.Fatal(err)
		}
	}
	start := func(mode state.InstanceMode, known bool) state.Instance {
		t.Helper()
		values, err := store.RuntimeAppValuesForDeployment(ctx, acct.ID, app.ID, dep.ID)
		if err != nil {
			t.Fatal(err)
		}
		if values.ProjectConfig == nil {
			t.Fatal("boot inputs have no project configuration version")
		}
		instance, err := store.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateColdBooting), 128, state.DefaultLocalNodeName, "", string(mode))
		if err != nil {
			t.Fatal(err)
		}
		if known {
			instance, err = store.PublishInstanceRuntimeWithConfig(ctx, instance.ID, string(state.StateColdBooting), "fixture", "10.0.0.2", 1000, instance.WakeID,
				state.RuntimeConfigInputs{Scope: values.Scope, Boundary: time.Now().UTC(), ProjectConfig: values.ProjectConfig})
		} else {
			err = store.UpdateInstanceState(ctx, instance.ID, string(state.StateRunning))
		}
		if err != nil {
			t.Fatal(err)
		}
		return instance
	}

	publish(`{"CHECKOUT_TIMEOUT_MS":"fixture-timeout-old","CHECKOUT_OLD_ONLY":true,"region":"old"}`)
	activate()
	old := []state.Instance{start(state.InstanceModeService, true), start(state.InstanceModeService, true)}
	activate()
	publish(`{"CHECKOUT_TIMEOUT_MS":"fixture-timeout-new","CHECKOUT_NEW_ONLY":true,"region":"new"}`)
	start(state.InstanceModeService, false)
	start(state.InstanceModeMirror, true)

	path := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, path, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 2 {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	pair := path + "/" + history.Items[0].ID + "?against_activation=" + history.Items[1].ID + "&change_timeline=true"
	read := func(filter string) *api.ProjectReleaseChangeTimeline {
		t.Helper()
		var diff api.ProjectReleaseActivationDiff
		rec := guardDo(t, e, http.MethodGet, pair+"&change_kind="+filter, nil, &diff)
		if rec.Code != http.StatusOK || diff.ChangeTimeline == nil || len(diff.Workloads) != 0 {
			t.Fatalf("change timeline = %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "fixture-timeout") || strings.Contains(rec.Body.String(), old[0].WakeID) {
			t.Fatal("adoption response exposed configuration values or instance identity")
		}
		return diff.ChangeTimeline
	}

	wantChanges := []api.ProjectReleaseEnvironmentConfigChange{
		{Key: "CHECKOUT_NEW_ONLY", Kind: "added"},
		{Key: "CHECKOUT_OLD_ONLY", Kind: "removed"},
		{Key: "CHECKOUT_TIMEOUT_MS", Kind: "changed"},
	}
	checkProgress := func(current int64, versions ...api.ProjectReleaseConfigAdoptionVersion) {
		t.Helper()
		page := read("config")
		adoption := page.RuntimeConfigAdoption
		if len(page.Items) != 0 || adoption == nil || adoption.Status != api.ProjectReleaseConfigAdoptionObserved ||
			adoption.ObservedAt == nil || adoption.LatestVersion == nil || *adoption.LatestVersion != 2 || len(adoption.Workloads) != 1 {
			t.Fatalf("runtime adoption = %+v", adoption)
		}
		got := adoption.Workloads[0]
		if got.AppID != app.ID || got.DeploymentID != dep.ID || got.Running != 3 || got.Current != current ||
			got.Behind != 2-current || got.Unknown != 1 || !slices.Equal(got.Versions, versions) {
			t.Fatalf("runtime adoption with %d current = %+v", current, got)
		}
		if current == 2 {
			if len(adoption.VersionDiffs) != 0 {
				t.Fatalf("unexpected version diffs after convergence: %+v", adoption.VersionDiffs)
			}
			return
		}
		if len(adoption.VersionDiffs) != 1 || adoption.VersionDiffs[0].FromVersion != 1 ||
			adoption.VersionDiffs[0].Coverage != api.ProjectReleaseImpactComplete || !slices.Equal(adoption.VersionDiffs[0].Changes, wantChanges) {
			t.Fatalf("version diffs = %+v", adoption.VersionDiffs)
		}
	}

	checkProgress(0, api.ProjectReleaseConfigAdoptionVersion{Version: 1, Instances: 2})
	for i, instance := range old {
		if err := store.UpdateInstanceState(ctx, instance.ID, string(state.StateStopped)); err != nil {
			t.Fatal(err)
		}
		start(state.InstanceModeService, true)
		if i == 0 {
			checkProgress(1, api.ProjectReleaseConfigAdoptionVersion{Version: 2, Instances: 1}, api.ProjectReleaseConfigAdoptionVersion{Version: 1, Instances: 1})
		}
	}
	checkProgress(2, api.ProjectReleaseConfigAdoptionVersion{Version: 2, Instances: 2})
	if page := read("activation"); page.RuntimeConfigAdoption != nil {
		t.Fatalf("activation-only page included runtime adoption: %+v", page.RuntimeConfigAdoption)
	}
	activate()
	if result := read("config").RuntimeConfigAdoption; result == nil || result.Status != api.ProjectReleaseConfigAdoptionInactive || result.LatestVersion != nil || len(result.Workloads) != 0 {
		t.Fatalf("inactive graph adoption = %+v", result)
	}
}
