package reconcile

// adr: 20261219113705 — amendment 5, an adopted app keeps its start command.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectDeployKeepsOwnerStartCommand(t *testing.T) {
	const owner = "python worker_http.py"
	for _, tc := range []struct {
		name, owner, want string
		workload          reposcan.Workload
	}{
		{"source declares none", owner, owner, reposcan.Workload{}},
		{"inferred from the framework", owner, owner, reposcan.Workload{Command: []string{"npm run start"}, CommandShell: true, CommandInferred: true}},
		{"declared by the source", owner, "node api.js", reposcan.Workload{Command: []string{"node api.js"}, CommandShell: true}},
		{"prebuilt image", owner, "", reposcan.Workload{Image: "nginx"}},
		{"app without its own", "", "npm run start", reposcan.Workload{Command: []string{"npm run start"}, CommandShell: true, CommandInferred: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.workload
			w.Name, w.Class, w.SourceSHA256 = "api", reposcan.ClassHTTP, "new"
			app := state.App{ID: "a", Slug: "api", WorkloadName: "api", WorkloadClass: state.WorkloadClassHTTP, StartCommand: tc.owner,
				Manifest: state.AppManifest{AddedToProject: true, OwnerStartCommand: tc.owner}}
			actions := workloadDiff(reposcan.Result{Workloads: []reposcan.Workload{w}}, state.Project{ID: "p"}, []state.App{app}, nil)
			if len(actions) != 1 || actions[0].Op != "update" || actions[0].StartCommand != tc.want {
				t.Fatalf("actions = %+v, want one update with start command %q", actions, tc.want)
			}
			applied := ApplyScannedWorkloadToApp(app, w, nil)
			if applied.StartCommand != tc.want || applied.Manifest.OwnerStartCommand != tc.owner {
				t.Fatalf("applied start = %q (owner %q), want %q", applied.StartCommand, applied.Manifest.OwnerStartCommand, tc.want)
			}
		})
	}
}

// Project deploys stored `go run .` for plain Go apps. An atomic release,
// which cannot change settings, still accepts such an app.
func TestSafeReleaseAcceptsStoredLocalGoStart(t *testing.T) {
	w := reposcan.Workload{Name: "api", Class: reposcan.ClassHTTP, Source: "root-floor", SourceSHA256: "new"}
	app := ApplyScannedWorkloadToApp(state.App{ID: "a", Slug: "api"}, w, nil)
	app.StartCommand = "go run ."
	if _, err := ProjectSafeSourceApps([]state.App{app}, reposcan.Result{Workloads: []reposcan.Workload{w}}); err != nil {
		t.Fatalf("stored go run start: %v", err)
	}
	app.StartCommand = "./other"
	if _, err := ProjectSafeSourceApps([]state.App{app}, reposcan.Result{Workloads: []reposcan.Workload{w}}); err == nil {
		t.Fatal("an atomic release accepted a changed start command")
	}
}
