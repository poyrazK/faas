package reconcile

// adr: 20261219113705 — amendment 4, deploys keep apps added outside the source.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeployKeepsAddedAppUntilSourceNamesIt(t *testing.T) {
	project := state.Project{ID: "p", Slug: "shop"}
	web := reposcan.Workload{Name: "web", Class: reposcan.ClassHTTP, SourceSHA256: "one"}
	added := state.App{ID: "added", Slug: "tools", WorkloadName: "tools", WorkloadClass: state.WorkloadClassHTTP, RAMMB: 256, MaxConcurrency: 1,
		Manifest: state.AppManifest{AddedToProject: true}}
	if actions := workloadDiff(reposcan.Result{Workloads: []reposcan.Workload{web}}, project, []state.App{added}, nil); len(actions) != 1 || actions[0].Op != "create" {
		t.Fatalf("actions for a source that never named the added app = %+v, want only web created", actions)
	}

	tools := reposcan.Workload{Name: "tools", Class: reposcan.ClassHTTP, SourceSHA256: "two"}
	named := ApplyScannedWorkloadToApp(added, tools, nil)
	if named.Manifest.AddedToProject {
		t.Fatal("a source that names the app must take it over")
	}
	// Taking the app over is an update even when no setting differs.
	matching := named
	matching.Manifest.AddedToProject = true
	if actions := workloadDiff(reposcan.Result{Workloads: []reposcan.Workload{tools}}, project, []state.App{matching}, nil); len(actions) != 1 || actions[0].Op != "update" {
		t.Fatalf("actions for a source that names the added app = %+v, want one update", actions)
	}
	actions := workloadDiff(reposcan.Result{Workloads: []reposcan.Workload{web}}, project, []state.App{named}, nil)
	if len(actions) != 2 || actions[1].Op != "remove" || actions[1].App.ID != added.ID {
		t.Fatalf("actions after the source drops the app = %+v, want web created and tools removed", actions)
	}
}
