package deployreadiness

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// An atomic check reports datastore membership against the project's record
// as a definite pass or block, so a clean check stays complete
// (ADR-20261019120004 amendment 2).
func TestCheckAtomicDatastores(t *testing.T) {
	store := state.NewMemStore()
	account, project, _ := seedReadiness(t, store)
	scan := reposcan.Result{Managed: []reposcan.Managed{{Name: "db", Kind: "postgres"}}}
	check := func() (bool, []api.ProjectDeploymentCheck) {
		r := newReport(project.Slug, api.ProjectDeploymentCheckRequest{Environment: "production"})
		ok := checkAtomicDatastores(t.Context(), r, store, account, project, scan)
		return ok, r.Checks
	}

	if ok, checks := check(); ok || len(checks) != 1 || checks[0].Code != "atomic_datastores_changed" || checks[0].Status != "blocked" {
		t.Fatalf("unrecorded project = %v %+v, want blocked", ok, checks)
	}
	must(t, store.SetProjectComposeDatastores(t.Context(), account.ID, project.ID, []string{"db"}))
	if ok, checks := check(); !ok || len(checks) != 1 || checks[0].Code != "atomic_datastores_unchanged" || checks[0].Status != "passed" {
		t.Fatalf("recorded and unchanged = %v %+v, want passed", ok, checks)
	}
	must(t, store.SetProjectComposeDatastores(t.Context(), account.ID, project.ID, []string{"db", "cache"}))
	if ok, checks := check(); ok || checks[0].Status != "blocked" {
		t.Fatalf("removed datastore = %v %+v, want blocked", ok, checks)
	}
	scan.Managed = nil
	must(t, store.SetProjectComposeDatastores(t.Context(), account.ID, project.ID, nil))
	if ok, checks := check(); !ok || len(checks) != 0 {
		t.Fatalf("no datastores = %v %+v, want nothing to report", ok, checks)
	}
}
