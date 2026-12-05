package mcpmanagement

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFirstDeployQuotaStopsUnchangedRetry(t *testing.T) {
	m := &management{}
	account := api.AccountResponse{Plan: "free", AppCount: 1, Limits: api.AccountLimits{DeployedApps: 1}}
	err := firstDeployCapacity(account)
	if err == nil {
		t.Fatal("full account admitted")
	}
	for _, tool := range []string{"gregale_plan_upload_deploy", "gregale_apply_upload_deploy"} {
		got := m.toolErrorForCall(tool, applyArgs{PlanID: "original"}, err).StructuredContent.(ToolError)
		if got.Code != api.CodePlanLimitApps || got.Recovery.Action != "stop" || got.Recovery.ReuseInputs || got.Recovery.Tool != "" || got.Hint == "" {
			t.Fatalf("incorrect recovery for %s: %+v", tool, got)
		}
	}
	account.KeyOrg = &api.KeyOrg{Slug: "team"}
	if err := firstDeployCapacity(account); err != nil {
		t.Fatal("personal capacity misapplied to an org")
	}
	account.KeyOrg, account.AppCount = nil, 0
	if err := firstDeployCapacity(account); err != nil {
		t.Fatal("spare capacity refused")
	}
}
