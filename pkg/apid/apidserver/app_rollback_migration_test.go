package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppRollbackTargetsBlockCrossedMigrations(t *testing.T) {
	f := newSwitchFixture(t)
	got := f.do(t, http.MethodGet, "/v1/apps/"+f.slug+"/rollbacks/targets", nil)
	var out api.AppRollbackTargets
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &out) != nil || out.CurrentDeploymentID != f.v3.ID || len(out.Targets) < 2 {
		t.Fatalf("targets: %d %s", got.Code, got.Body)
	}
	for _, target := range out.Targets {
		if target.DeploymentID == f.v1.ID && !target.Ready && target.BlockerCode == api.CodeRollbackCrossesRelease && target.Blocker != "" {
			return
		}
	}
	t.Fatalf("missing migration guard: %+v", out)
}
