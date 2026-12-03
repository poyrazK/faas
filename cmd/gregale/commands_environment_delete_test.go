package main_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// Hunt 32 H32-36: apid had DELETE /v1/projects/{slug}/environments/{env} but
// the CLI had no command, so a stage environment could not be removed. Prod
// hunt r89: --yes also retires the environment's deployments, and without it
// the command only reads what would go and deletes nothing.
func TestEnvironmentDeleteSendsDeleteWithConfirmation(t *testing.T) {
	main.ResetJSONOut(t)
	f := main.AuthedFakeAPI(t, ``, http.StatusNoContent)
	if code := main.CmdProjectsEnvironments([]string{"delete", "shop", "staging", "--yes"}); code != 0 {
		t.Fatalf("environment delete exit = %d, want 0", code)
	}
	if *f.SawMethod() != http.MethodDelete || *f.SawPath() != "/v1/projects/shop/environments/staging" || *f.SawQuery() != "retire_deployments=true" {
		t.Fatalf("request = %s %s?%s, want DELETE /v1/projects/shop/environments/staging?retire_deployments=true", *f.SawMethod(), *f.SawPath(), *f.SawQuery())
	}

	f = main.AuthedFakeAPI(t, `{"project_slug":"shop","environment":"staging","workloads":[{"workload_slug":"web","deployment_id":"d1","status":"live"}]}`, http.StatusOK)
	_, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.CmdProjectsEnvironments([]string{"rm", "shop", "staging"}); code != 1 || *f.SawMethod() != http.MethodGet {
		t.Fatalf("delete without --yes exit = %d request = %q, want a read and no delete", code, *f.SawMethod())
	}
}
