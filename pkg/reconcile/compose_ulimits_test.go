// adr: 20261208170000
package reconcile

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestComposeUlimitsReconcile(t *testing.T) {
	store := newFakeStore()
	_, project := seedProject(t, store, state.ProjectScanSourceCompose, "main")
	service := NewService(store, newFakeAuditor(store), nil)
	limits := []api.Ulimit{{Name: "memlock", Soft: -1, Hard: -1}}
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{{
		Name: "search", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP, SourceSHA256: "accepted",
		Ulimits: limits, Ports: []int{80}, Tier: reposcan.TierCompose, Source: "compose.yaml: search",
	}}}
	result, err := service.Reconcile(context.Background(), project, scan, "", "main", nil)
	if err != nil || len(result.Added) != 1 {
		t.Fatalf("create = %+v, %v", result, err)
	}
	app := result.Added[0]
	if !reflect.DeepEqual(app.Manifest.ProjectUlimits, limits) {
		t.Fatalf("manifest ulimits %+v", app.Manifest.ProjectUlimits)
	}
	app.Manifest.ProjectSourceSHA256 = "accepted"
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Manifest: &app.Manifest}); err != nil {
		t.Fatal(err)
	}
	if result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil); err != nil || len(result.Changed) != 0 {
		t.Fatalf("unchanged reapply = %+v, %v", result, err)
	}
	scan.Workloads[0].Ulimits = nil
	result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil)
	if err != nil || len(result.Changed) != 1 || result.Changed[0].Manifest.ProjectUlimits != nil {
		t.Fatalf("removed ulimits kept: %+v, %v", result, err)
	}
}

func TestComposeUlimitsDiff(t *testing.T) {
	w := reposcan.Workload{Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP,
		Ulimits: []api.Ulimit{{Name: "nproc", Soft: 100, Hard: 100}}}
	app := state.App{WorkloadName: "api", WorkloadClass: workloadClassFromScan(w)}
	applyProjectImage(&app.Manifest, w)
	if changed := diffFieldsChanged(app, w, resolveStartCommand(w)); slices.Contains(changed, "ulimits") {
		t.Fatalf("matching ulimits reported changed: %v", changed)
	}
	w.Ulimits = []api.Ulimit{{Name: "nproc", Soft: 100, Hard: 200}}
	if changed := diffFieldsChanged(app, w, resolveStartCommand(w)); !slices.Contains(changed, "ulimits") {
		t.Fatalf("changed ulimits not reported: %v", changed)
	}
}
