// adr: 20261208090000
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

func TestComposeHostsReconcile(t *testing.T) {
	store := newFakeStore()
	_, project := seedProject(t, store, state.ProjectScanSourceCompose, "main")
	service := NewService(store, newFakeAuditor(store), nil)
	hosts := []api.HostEntry{{Host: "db.internal", IP: "203.0.113.7"}}
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{{
		Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP, SourceSHA256: "accepted",
		Hostname: "api-1", ExtraHosts: hosts, Ports: []int{80}, Tier: reposcan.TierCompose, Source: "compose.yaml: api",
	}}}
	result, err := service.Reconcile(context.Background(), project, scan, "", "main", nil)
	if err != nil || len(result.Added) != 1 {
		t.Fatalf("create = %+v, %v", result, err)
	}
	app := result.Added[0]
	if app.Manifest.ProjectHostname != "api-1" || !reflect.DeepEqual(app.Manifest.ProjectExtraHosts, hosts) {
		t.Fatalf("manifest hostname %q extra_hosts %+v", app.Manifest.ProjectHostname, app.Manifest.ProjectExtraHosts)
	}
	app.Manifest.ProjectSourceSHA256 = "accepted"
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Manifest: &app.Manifest}); err != nil {
		t.Fatal(err)
	}
	if result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil); err != nil || len(result.Changed) != 0 {
		t.Fatalf("unchanged reapply = %+v, %v", result, err)
	}
	scan.Workloads[0].Hostname, scan.Workloads[0].ExtraHosts = "", nil
	result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil)
	if err != nil || len(result.Changed) != 1 || result.Changed[0].Manifest.ProjectHostname != "" || result.Changed[0].Manifest.ProjectExtraHosts != nil {
		t.Fatalf("removed hostname and extra_hosts kept: %+v, %v", result, err)
	}
}

func TestComposeHostsDiff(t *testing.T) {
	w := reposcan.Workload{Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP,
		Hostname: "api-1", ExtraHosts: []api.HostEntry{{Host: "a", IP: "203.0.113.1"}}}
	app := state.App{WorkloadName: "api", WorkloadClass: workloadClassFromScan(w)}
	applyProjectImage(&app.Manifest, w)
	if changed := diffFieldsChanged(app, w, resolveStartCommand(w)); slices.Contains(changed, "hostname") || slices.Contains(changed, "extra_hosts") {
		t.Fatalf("matching hosts reported changed: %v", changed)
	}
	w.Hostname = "api-2"
	w.ExtraHosts = []api.HostEntry{{Host: "a", IP: "203.0.113.2"}}
	changed := diffFieldsChanged(app, w, resolveStartCommand(w))
	if !slices.Contains(changed, "hostname") || !slices.Contains(changed, "extra_hosts") {
		t.Fatalf("changed hosts not reported: %v", changed)
	}
}
