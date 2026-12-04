package apidserver

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionProjectPreviewMatchesSelectiveApply(t *testing.T) {
	s, store, _, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	archive := func(apiContent, webContent string) []byte {
		const dockerfile = "FROM scratch\nCOPY marker /marker\n"
		return buildSourceRefTarGzWithEntries(t, map[string]string{
			"repo/compose.yaml":   "services:\n  api:\n    build: ./api\n    ports: ['8080:8080']\n  web:\n    build: ./web\n    ports: ['8081:8080']\n",
			"repo/api/Dockerfile": dockerfile, "repo/api/marker": apiContent,
			"repo/web/Dockerfile": dockerfile, "repo/web/marker": webContent,
		})
	}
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
	assertPlan := func(src []byte, want, unaffected []string) {
		t.Helper()
		var plan api.PlanResponse
		if err := json.Unmarshal(request("/v1/projects/scan", src), &plan); err != nil {
			t.Fatal(err)
		}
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

	base := archive("base", "base")
	initial := apply(base)
	both := []string{"api", "web"}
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
	assertPlan(base, nil, both)
	if got := buildSlugs(apply(base)); len(got) != 0 {
		t.Fatalf("unchanged apply created %v", got)
	}
	webOnly := archive("base", "web-edit")
	assertPlan(webOnly, []string{"web"}, []string{"api"})
	assertPlan(archive("shared-edit", "shared-edit"), both, nil)
	if newBuilds != 0 {
		t.Fatalf("unchanged apply and dry runs created %d builds", newBuilds)
	}
	webApply := apply(webOnly)
	if got := buildSlugs(webApply); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("frontend-only apply built %v", got)
	}
	if err := store.MemStore.UpdateDeploymentStatus(t.Context(), webApply.Builds[0].DeploymentID, state.DeployFailed, "fixture"); err != nil {
		t.Fatal(err)
	}
	// Source is unchanged after a failed candidate, but a retry must still be
	// predicted even though the original release remains live.
	assertPlan(webOnly, []string{"web"}, []string{"api"})
}
