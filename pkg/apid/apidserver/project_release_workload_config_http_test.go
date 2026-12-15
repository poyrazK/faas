package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseWorkloadConfigReview(t *testing.T) {
	ctx := t.Context()
	env := apidserver.Setup(t, api.PlanPro)
	store, account := *env.Store(), *env.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "workload-config-review"})
	if err != nil {
		t.Fatal(err)
	}
	const staging = "staging"
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: staging}); err != nil {
		t.Fatal(err)
	}
	const key = "QUEUE_BATCH_SIZE"
	const timeoutKey = "REQUEST_TIMEOUT_MS"
	set := func(app, scope, key, value string) {
		t.Helper()
		path := "/v1/apps/" + app + "/env/" + key + "?scope=" + scope + "&guard=false"
		if rec := env.Do(t, http.MethodPut, path, api.PutAppEnvRequest{Value: value}, nil); rec.Code != http.StatusOK {
			t.Fatalf("save override %s/%s = %d %s", app, scope, rec.Code, rec.Body)
		}
	}
	publishShared := func(value string) {
		t.Helper()
		doc, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(`{"REQUEST_TIMEOUT_MS":"` + value + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{AccountID: account.ID, ProjectID: project.ID,
			EnvironmentSlug: staging, Values: doc, ConfigHash: hash}); err != nil {
			t.Fatal(err)
		}
	}
	publishShared("private-shared-before")
	var members []state.ProjectReleaseMember
	for _, slug := range []string{"api", "worker"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug,
			WorkloadName: slug, Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		set(slug, staging, key, "private-stage-original")
		if slug == "api" {
			set(slug, staging, timeoutKey, "private-api-override")
		}
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: staging, ImageDigest: "sha256:workload-config-" + slug})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		members = append(members, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: dep.ID})
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, staging, 1800, members); err != nil {
			t.Fatal(err)
		}
	}
	activate()
	base := "/v1/projects/" + project.Slug + "/environments/staging/release-sets/activations"
	rec := env.Do(t, http.MethodGet, base, nil, nil)
	var history api.ProjectReleaseActivationPage
	if err := json.Unmarshal(rec.Body.Bytes(), &history); err != nil || rec.Code != http.StatusOK || len(history.Items) == 0 {
		t.Fatalf("history = %d %s", rec.Code, rec.Body)
	}
	anchor := history.Items[0]
	set("worker", staging, key, "private-stage-changed")
	worker := members[1]
	boot := func(value string) {
		t.Helper()
		instance, err := store.CreateInstanceWithMode(ctx, worker.AppID, worker.DeploymentID, string(state.StateColdBooting), 128,
			state.DefaultLocalNodeName, "", string(state.InstanceModeService))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.PublishInstanceRuntimeWithConfig(ctx, instance.ID, instance.State, "fixture", "10.0.0.2", 1000, instance.WakeID,
			state.RuntimeConfigInputs{Scope: staging, Boundary: time.Now(), Variables: map[string]string{key: value}}); err != nil {
			t.Fatal(err)
		}
	}
	boot("private-stage-changed")
	set("worker", "default", key, "private-default-override")
	set("worker", staging, key, "private-stage-original")
	publishShared("private-shared-after")
	boot("private-stage-original")
	path := base + "/" + anchor.ID + "?change_timeline=true&since_activation=true&change_kind="
	read := func(kind, extra string) *api.ProjectReleaseChangeTimeline {
		t.Helper()
		rec := env.Do(t, http.MethodGet, path+kind+extra, nil, nil)
		var diff api.ProjectReleaseActivationDiff
		if err := json.Unmarshal(rec.Body.Bytes(), &diff); err != nil || rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "private-") ||
			diff.Activation.ID != anchor.ID || diff.ChangeTimeline == nil || diff.ChangeTimeline.Through == nil {
			t.Fatalf("workload review = %d %s", rec.Code, rec.Body)
		}
		return diff.ChangeTimeline
	}
	assertEffective := func(page *api.ProjectReleaseChangeTimeline) {
		t.Helper()
		effective := page.EffectiveConfig
		if effective == nil || effective.Coverage != api.ProjectReleaseImpactComplete || len(effective.Workloads) != 2 {
			t.Fatalf("effective comparison = %+v", effective)
		}
		apiOnly, workerOnly := effective.Workloads[0], effective.Workloads[1]
		if apiOnly.AppSlug != "api" || apiOnly.ChangedCount != 0 || apiOnly.MaskedCount != 1 || len(apiOnly.Keys) != 1 ||
			apiOnly.Keys[0] != (api.ProjectReleaseEffectiveConfigKey{Key: timeoutKey, Kind: api.ProjectEffectiveConfigMasked,
				FromOrigin: api.ReleaseDiffAppConfig, ToOrigin: api.ReleaseDiffAppConfig}) ||
			workerOnly.AppSlug != "worker" || workerOnly.ChangedCount != 1 || len(workerOnly.Keys) != 1 ||
			workerOnly.Keys[0] != (api.ProjectReleaseEffectiveConfigKey{Key: timeoutKey, Kind: api.ProjectEffectiveConfigChanged,
				FromOrigin: api.ReleaseDiffProjectEnvironmentConfig, ToOrigin: api.ReleaseDiffProjectEnvironmentConfig}) {
			t.Fatalf("effective workloads = %+v", effective.Workloads)
		}
	}
	assertRestored := func(page *api.ProjectReleaseChangeTimeline) {
		t.Helper()
		if len(page.Items) != 2 || len(page.Sources) != 1 || page.Sources[0].Coverage != api.ProjectReleaseImpactComplete {
			t.Fatalf("workload timeline = %+v", page)
		}
		for _, event := range page.Items {
			change := event.WorkloadConfig
			if change == nil || change.AppSlug != "worker" || change.Scope != staging || change.ChangeCount != 1 ||
				len(change.Changes) != 1 || change.Changes[0] != (api.ProjectReleaseEnvironmentConfigChange{Key: key, Kind: "changed"}) {
				t.Fatalf("workload revision = %+v", change)
			}
		}
		net := page.WorkloadConfig
		if net == nil || len(net.Workloads) != 2 || net.Workloads[0].AppSlug != "api" || net.Workloads[1].AppSlug != "worker" ||
			net.Workloads[0].ChangeCount != 0 || net.Workloads[1].ChangeCount != 0 || net.Workloads[1].ToRevision <= net.Workloads[1].FromRevision {
			t.Fatalf("net workload changes = %+v", net)
		}
	}
	first := read("workload_config", "")
	assertRestored(first)
	assertEffective(first)
	adoption := first.WorkloadConfigAdoption
	if adoption == nil || adoption.Status != api.ProjectReleaseConfigAdoptionObserved || adoption.ObservedAt == nil || len(adoption.Workloads) != 1 ||
		adoption.Workloads[0].AppSlug != "worker" || adoption.Workloads[0].Running != 2 || adoption.Workloads[0].Matching != 1 ||
		adoption.Workloads[0].Different != 1 || adoption.Workloads[0].Unknown != 0 {
		t.Fatalf("workload adoption = %+v", adoption)
	}
	activate()
	set("worker", staging, key, "private-after-cutoff")
	publishShared("private-shared-before")
	cutoff := "&change_through=" + url.QueryEscape(first.Through.Format(time.RFC3339Nano))
	pinned := read("workload_config", cutoff)
	assertRestored(pinned)
	assertEffective(pinned)
	shared := read("config", cutoff)
	assertEffective(shared)
	if shared.WorkloadConfig != nil {
		t.Fatalf("shared filter returned the workload-only section %+v", shared.WorkloadConfig)
	}
	if pinned.WorkloadConfigAdoption == nil || pinned.WorkloadConfigAdoption.Status != api.ProjectReleaseConfigAdoptionInactive ||
		len(pinned.WorkloadConfigAdoption.Workloads) != 0 {
		t.Fatalf("inactive workload adoption = %+v", pinned.WorkloadConfigAdoption)
	}
}
