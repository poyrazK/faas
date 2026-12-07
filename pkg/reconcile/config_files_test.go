// adr: 20261206120000
package reconcile

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestConfigFilesReconcile(t *testing.T) {
	store := newFakeStore()
	_, project := seedProject(t, store, state.ProjectScanSourceCompose, "main")
	service := NewService(store, newFakeAuditor(store), nil)
	files := []api.ConfigFile{{Target: "/etc/nginx/nginx.conf", Content: []byte("server {}")}}
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{{
		Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP, SourceSHA256: "accepted",
		ConfigFiles: files, Ports: []int{80}, Tier: reposcan.TierCompose, Source: "compose.yaml: api",
	}}}
	result, err := service.Reconcile(context.Background(), project, scan, "", "main", nil)
	if err != nil || len(result.Added) != 1 {
		t.Fatalf("create = %+v, %v", result, err)
	}
	app := result.Added[0]
	if !reflect.DeepEqual(app.Manifest.ProjectConfigFiles, files) {
		t.Fatalf("config files = %+v", app.Manifest.ProjectConfigFiles)
	}
	app.Manifest.ProjectSourceSHA256 = "accepted"
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Manifest: &app.Manifest}); err != nil {
		t.Fatal(err)
	}
	if result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil); err != nil || len(result.Changed) != 0 {
		t.Fatalf("unchanged reapply = %+v, %v", result, err)
	}
	scan.Workloads[0].ConfigFiles = []api.ConfigFile{{Target: "/etc/nginx/nginx.conf", Content: []byte("server { listen 81; }")}}
	result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil)
	if err != nil || len(result.Changed) != 1 || !reflect.DeepEqual(result.Changed[0].Manifest.ProjectConfigFiles, scan.Workloads[0].ConfigFiles) {
		t.Fatalf("changed config = %+v, %v", result, err)
	}
	scan.Workloads[0].ConfigFiles = nil
	result, err = service.Reconcile(t.Context(), project, scan, "", "main", nil)
	if err != nil || len(result.Changed) != 1 || result.Changed[0].Manifest.ProjectConfigFiles != nil {
		t.Fatalf("removed config files kept: %+v, %v", result, err)
	}
}

func TestConfigFilesDiff(t *testing.T) {
	w := reposcan.Workload{Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP,
		ConfigFiles: []api.ConfigFile{{Target: "/a", Content: []byte("x")}}}
	app := state.App{WorkloadName: "api", WorkloadClass: workloadClassFromScan(w)}
	applyProjectImage(&app.Manifest, w)
	if changed := diffFieldsChanged(app, w, resolveStartCommand(w)); slices.Contains(changed, "config_files") {
		t.Fatalf("matching files reported changed: %v", changed)
	}
	w.ConfigFiles = []api.ConfigFile{{Target: "/a", Mode: 0o400, Content: []byte("x")}}
	if changed := diffFieldsChanged(app, w, resolveStartCommand(w)); !slices.Contains(changed, "config_files") {
		t.Fatalf("mode change not reported: %v", changed)
	}
}

func TestConfigFilesDiffFromAPlanDigest(t *testing.T) {
	files := []api.ConfigFile{{Target: "/a", Content: []byte("x")}, {Target: "/b", Content: []byte("y")}}
	w := reposcan.Workload{Name: "api", Image: "docker.io/library/nginx:1.27", Class: reposcan.ClassHTTP, ConfigFiles: files}
	app := state.App{WorkloadName: "api", WorkloadClass: workloadClassFromScan(w)}
	applyProjectImage(&app.Manifest, w)
	// A deployment check rebuilds the workload from a plan, which carries
	// only the digest, in whatever order the Compose file lists them.
	fromPlan := w
	fromPlan.ConfigFiles = nil
	fromPlan.ConfigFilesSHA256 = api.ConfigFilesDigest([]api.ConfigFile{files[1], files[0]})
	if changed := diffFieldsChanged(app, fromPlan, resolveStartCommand(fromPlan)); slices.Contains(changed, "config_files") {
		t.Fatalf("unchanged configs reported changed from a plan: %v", changed)
	}
	fromPlan.ConfigFilesSHA256 = api.ConfigFilesDigest(files[:1])
	if changed := diffFieldsChanged(app, fromPlan, resolveStartCommand(fromPlan)); !slices.Contains(changed, "config_files") {
		t.Fatalf("changed configs not reported from a plan: %v", changed)
	}
}

func TestConfigFilesAdmission(t *testing.T) {
	workloads := []reposcan.Workload{{Name: "web", Class: reposcan.ClassHTTP, Image: "example.com/web:v1",
		ConfigFiles: []api.ConfigFile{{Target: "/proc/x"}}}}
	reasons := WorkloadAdmissionReasons(workloads, nil, "")
	if !strings.Contains(strings.Join(reasons, "; "), "invalid configs") {
		t.Fatalf("admission = %v; want the invalid config", reasons)
	}
}
