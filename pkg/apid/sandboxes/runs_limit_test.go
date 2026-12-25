// adr: 20261215080439 amendment 4 — an account at its plan's
// SandboxDesktopRunsActiveMax active runs is refused a new one with a 429.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateRunRefusesAccountAtActiveCap(t *testing.T) {
	for _, plan := range []api.Plan{api.PlanPro, api.PlanScale} {
		t.Run(string(plan), func(t *testing.T) {
			limit := api.SandboxDesktopRunsActiveMax[plan.PlanIndex()]
			busy := &agentstore.SandboxDesktopRunsBusyError{Active: limit}
			p := (&sandboxes.Handler{}).CreateRunProblem(state.Account{Plan: plan}, agentstore.Sandbox{DesktopResolution: "1280x800"}, fmt.Errorf("create: %w", busy))
			if p.Status != http.StatusTooManyRequests || p.Code != api.CodeAgentLimit {
				t.Fatalf("problem = %d %q, want 429 %q", p.Status, p.Code, api.CodeAgentLimit)
			}
			if p.Limit == nil || *p.Limit != int64(limit) || p.Observed == nil || *p.Observed != int64(limit+1) {
				t.Fatalf("limit/observed = %v/%v, want %d/%d", p.Limit, p.Observed, limit, limit+1)
			}
		})
	}
}
