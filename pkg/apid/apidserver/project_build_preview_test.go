package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/featurehints"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionProjectPreviewMatchesSelectiveApply(t *testing.T) {
	s, store, _, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	archiveWithSettings := func(apiContent, webContent, config string) []byte {
		const dockerfile = "FROM scratch\nCOPY marker /marker\n"
		return buildSourceRefTarGzWithEntries(t, map[string]string{
			"repo/compose.yaml":   "services:\n  api:\n    build: ./api\n    ports: ['8080:8080']\n  web:\n    build: ./web\n    ports: ['8081:8080']\n" + config,
			"repo/api/Dockerfile": dockerfile, "repo/api/marker": apiContent,
			"repo/web/Dockerfile": dockerfile, "repo/web/marker": webContent,
		})
	}
	archive := func(apiContent, webContent string) []byte { return archiveWithSettings(apiContent, webContent, "") }
	request := func(path string, src []byte) []byte {
		t.Helper()
		rec := projectSourceTestRequest(t, s, key, path, "", nil, src)
		if rec.Code != 200 {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}
	apply := func(src []byte) api.ApplyResponse {
		t.Helper()
		var got api.ApplyResponse
		if err := json.Unmarshal(request("/v1/projects", src), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	buildSlugs := func(got api.ApplyResponse) []string {
		t.Helper()
		var out []string
		for _, build := range got.Builds {
			if build.Error != "" || build.DeploymentID == "" {
				t.Fatalf("unexpected build receipt: %+v", build)
			}
			app, err := store.MemStore.AppByID(t.Context(), build.AppID)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, app.Slug)
		}
		slices.Sort(out)
		return out
	}
	assertRows := func(plan api.PlanResponse, want, unaffected []string) {
		t.Helper()

		if len(plan.Workloads) != 2 || len(plan.Removed) != 0 {
			t.Fatalf("unexpected inventory: workloads=%+v removed=%v", plan.Workloads, plan.Removed)
		}
		var will, unchanged []string
		for _, row := range plan.WillDeploy {
			if row.Action != "update" {
				t.Fatalf("expected update, got %+v", row)
			}
			will = append(will, row.Slug)
		}
		for _, row := range plan.Unaffected {
			if row.Action != "noop" {
				t.Fatalf("expected noop, got %+v", row)
			}
			unchanged = append(unchanged, row.Slug)
		}
		slices.Sort(will)
		slices.Sort(unchanged)
		if !slices.Equal(will, want) || !slices.Equal(unchanged, unaffected) {
			t.Fatalf("will=%v unaffected=%v, want %v and %v", will, unchanged, want, unaffected)
		}
	}

	assertPlan := func(src []byte, want, unaffected []string) api.PlanResponse {
		t.Helper()
		var plan api.PlanResponse
		if err := json.Unmarshal(request("/v1/projects/scan", src), &plan); err != nil {
			t.Fatal(err)
		}
		assertRows(plan, want, unaffected)
		return plan
	}
	hasHint := func(plan api.PlanResponse, id, slug string) bool {
		for _, h := range plan.FeatureHints {
			if h.ID == id && (slug == "" || slices.Contains(h.Workloads, slug)) {
				return true
			}
		}
		return false
	}

	base := archive("base", "base")
	initial := apply(base)
	// The Compose service named "api" uses the project-prefixed app slug.
	const apiSlug = "demo-api"
	both := []string{apiSlug, "web"}
	if got := buildSlugs(initial); !slices.Equal(got, both) {
		t.Fatalf("initial build targets: %v", got)
	}
	for _, build := range initial.Builds {
		if err := store.MemStore.UpdateDeploymentStatus(t.Context(), build.DeploymentID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
	}
	newBuilds := 0
	store.onBuild = func(state.Deployment) { newBuilds++ }
	if !hasHint(assertPlan(base, nil, both), featurehints.IDProjectApplyOnlySecrets, "") {
		t.Fatal("source-only preview needs the apply-only secrets caveat")
	}
	if unchanged := apply(base); len(unchanged.Builds) != 0 || len(unchanged.WillDeploy) != 0 {
		t.Fatalf("unchanged apply receipt: %+v", unchanged)
	}
	configOnly := archiveWithSettings("base", "base", "    x-gregale-wake-ahead: false\n")
	configPreview := assertPlan(configOnly, nil, []string{apiSlug})
	if !hasHint(configPreview, featurehints.IDProjectConfigurationOnly, "web") {
		t.Fatalf("configuration-only preview missing: %+v", configPreview.FeatureHints)
	}
	attempt := strings.Repeat("c", 32)
	resp := projectSourceTestRequest(t, s, key, "/v1/projects", "", map[string]string{"attempt_id": attempt}, configOnly)
	if resp.Code != http.StatusOK {
		t.Fatalf("configuration-only apply: %d %s", resp.Code, resp.Body)
	}
	var configApply api.ApplyResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &configApply); err != nil {
		t.Fatal(err)
	}
	assertRows(configApply.PlanResponse, nil, []string{apiSlug})
	if !hasHint(configApply.PlanResponse, featurehints.IDProjectConfigurationOnly, "web") {
		t.Fatalf("configuration-only receipt missing: %+v", configApply.FeatureHints)
	}
	var webID string
	for _, app := range configApply.Apps {
		if app.Slug == "web" {
			webID = app.ID
		}
	}
	web, err := store.MemStore.AppByID(t.Context(), webID)
	if err != nil {
		t.Fatal(err)
	}
	wake, err := store.MemStore.GetServiceWakeAhead(t.Context(), web.AccountID, web.ID)
	if err != nil || wake.UpdatedAt.IsZero() || wake.Enabled || len(configApply.Builds) != 0 {
		t.Fatalf("expected persisted config without build, got wake=%+v builds=%+v err=%v", wake, configApply.Builds, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/project-submissions/"+attempt, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	saved := httptest.NewRecorder()
	s.handler().ServeHTTP(saved, req)
	var receipt api.ProjectSubmissionReceipt
	if err := json.Unmarshal(saved.Body.Bytes(), &receipt); err != nil || saved.Code != http.StatusOK {
		t.Fatalf("saved receipt: %d %s, err=%v", saved.Code, saved.Body, err)
	}
	if receipt.Status != "complete" || len(receipt.Apply.Builds) != 0 ||
		!slices.Equal(receipt.Apply.Unchanged, []string{"web"}) ||
		len(receipt.Apply.Apps) != 1 || receipt.Apply.Apps[0].Slug != "web" ||
		!hasHint(receipt.Apply.PlanResponse, featurehints.IDProjectConfigurationOnly, "web") {
		t.Fatalf("configuration-only apply lost when resuming: %+v", receipt)
	}

	assertPlan(configOnly, nil, both)
	if got := buildSlugs(apply(base)); len(got) != 0 {
		t.Fatalf("unchanged apply created %v", got)
	}
	webOnly := archive("base", "web-edit")
	assertPlan(webOnly, []string{"web"}, []string{apiSlug})
	assertPlan(archive("shared-edit", "shared-edit"), both, nil)
	if newBuilds != 0 {
		t.Fatalf("unchanged apply and dry runs created %d builds", newBuilds)
	}
	// The API's optional secret bundle is submitted only on apply.
	secretApply := projectSourceTestRequest(t, s, key, "/v1/projects", `{"DEMO_FIXTURE_SECRET":"fixture-value"}`, nil, base)
	if secretApply.Code != 200 {
		t.Fatalf("apply with fixture secret: %d %s", secretApply.Code, secretApply.Body)
	}
	var secretReceipt api.ApplyResponse
	if err := json.Unmarshal(secretApply.Body.Bytes(), &secretReceipt); err != nil {
		t.Fatal(err)
	}
	assertRows(secretReceipt.PlanResponse, both, nil)
	if got := buildSlugs(secretReceipt); !slices.Equal(got, both) {
		t.Fatalf("secret-only apply built %v", got)
	}
	for _, build := range secretReceipt.Builds {
		if err := store.MemStore.UpdateDeploymentStatus(t.Context(), build.DeploymentID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
	}

	webApply := apply(webOnly)
	assertRows(webApply.PlanResponse, []string{"web"}, []string{apiSlug})
	if got := buildSlugs(webApply); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("frontend-only apply built %v", got)
	}
	if err := store.MemStore.UpdateDeploymentStatus(t.Context(), webApply.Builds[0].DeploymentID, state.DeployFailed, "fixture"); err != nil {
		t.Fatal(err)
	}
	// Source is unchanged after a failed candidate, but a retry must still be
	// predicted even though the original release remains live.
	assertPlan(webOnly, []string{"web"}, []string{apiSlug})

}

func TestProjectPreviewResourceBindingNotes(t *testing.T) {
	workloads := []reposcan.Workload{
		{Name: "api", AppSlug: "my-api"},
		{Name: "web", AppSlug: "my-web"},
	}
	bindings := projectBindingNotes(workloads,
		[]resolvedManagedPostgresBinding{{appSlug: "my-api"}},
		[]resolvedManifestBucket{{appSlug: "my-web"}},
		map[string]composePostgresProvision{"db": {bindings: []projectsetup.ManagedConsumer{{Workload: "api"}}}},
		map[string]composeRedisProvision{"cache": {bindings: []composeRedisBinding{{Workload: "web", Value: "fixture-not-for-output"}}}},
	)
	if !slices.Equal(bindings["my-api"], []string{"managed PostgreSQL binding reconciliation"}) ||
		!slices.Equal(bindings["my-web"], []string{"bucket binding reconciliation", "managed cache binding reconciliation"}) {
		t.Fatalf("bad resource notes: %v", bindings)
	}
	s := &server{}
	apps := []state.App{{ID: "a", Slug: "my-api", WorkloadName: "api"}, {ID: "b", Slug: "my-web", WorkloadName: "web"}}
	plan := &scanPlanResponse{WillDeploy: []api.PlanAffectedApp{
		{Slug: "my-api", ID: "a", Action: "update"}, {Slug: "my-web", ID: "b", Action: "update"},
	}}
	config, err := s.projectBuildConfigurations(t.Context(), state.Account{}, scanPlanRequest{Environment: "default"}, plan, workloads, apps, bindings)
	if err != nil {
		t.Fatal(err)
	}
	projectBuildPartition(plan, config, func(api.PlanAffectedApp) (bool, bool) { return false, false })
	if len(plan.Unaffected) != 0 || len(plan.WillDeploy) != 0 || len(plan.FeatureHints) != 2 {
		t.Fatalf("binding targets lost from configuration section: %+v", plan)
	}
}

type previewBatchSpy struct {
	state.Store // teststorecheck:allow implements the optional project preview batch reader that statetest.Store would hide
	reads       int
	states      map[string]state.ProjectPreviewState
}

func (s *previewBatchSpy) ReadProductionProjectPreview(_ context.Context, _ string, _ []string, _ bool) (map[string]state.ProjectPreviewState, error) {
	s.reads++
	return s.states, nil
}

func TestProjectPreviewBatchesIdleLookupsAndRetainsRecovery(t *testing.T) {
	spy := &previewBatchSpy{states: map[string]state.ProjectPreviewState{
		"healthy": {LiveID: "base", LatestID: "base", LatestStatus: state.DeployLive},
		"failed":  {LiveID: "before", LatestID: "broken", LatestStatus: state.DeployFailed, LatestScope: "default"},
		"fresh":   {},
		"stage":   {LiveID: "before", LatestID: "stage-failed", LatestStatus: state.DeployFailed, LatestScope: "staging"},
		"active":  {LatestID: "candidate", LatestStatus: state.DeployBuilding},
	}}
	s := &server{store: spy}
	selected := []state.App{{ID: "healthy"}, {ID: "failed"}, {ID: "fresh"}, {ID: "stage"}, {ID: "active"}}
	got, err := s.projectPreviewBuildTargets(t.Context(), state.Account{}, "project", selected, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, app := range got {
		ids = append(ids, app.ID)
	}
	if spy.reads != 1 || !slices.Equal(ids, []string{"failed", "fresh"}) {
		t.Fatalf("batched reads=%d builds=%v", spy.reads, ids)
	}
}
