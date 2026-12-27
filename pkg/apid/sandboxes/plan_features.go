package sandboxes

import (
	"github.com/onebox-faas/faas/pkg/api"
)

// planFeatureLimit refuses a create that asks for a feature the plan does not
// carry (ADR-20261222150000 §2): each is named by the limit that is 0 or
// false on the plan. The checks further down this package bound a feature
// the plan has; these refuse one it lacks, where nothing else did: a Free
// session is a plain ephemeral one on the package registries.
//
// A template, an image or a snapshot is refused even when the account still
// holds one from a plan it left.
func planFeatureLimit(plan api.Plan, in api.CreateSandboxRequest) *api.Problem {
	idx := plan.PlanIndex()
	for _, f := range []struct {
		asked bool
		limit string
		has   bool
	}{
		{in.Browser, "SandboxBrowserActionsMax", api.SandboxBrowserActionsMax[idx] > 0},
		{in.Network != nil && in.Network.Mode == api.SandboxNetworkWeb, "SandboxWebDistinctDomains", api.SandboxWebDistinctDomains[idx] > 0},
		{in.Docker, "SandboxDockerEnabled", api.SandboxDockerEnabled[idx]},
		{in.Template != "", "SandboxTemplatesMax", api.SandboxTemplatesMax[idx] > 0},
		{in.Image != "", "AgentImageLayerMaxMB", api.AgentImageLayerMaxMB[idx] > 0},
		{in.SnapshotID != "", "SandboxSnapshotBytesPerAccount", api.SandboxSnapshotBytesPerAccount[idx] > 0},
		{in.SnapshotOnExit, "SandboxCheckpointsMax", api.SandboxCheckpointsMax[idx] > 0},
	} {
		if f.asked && !f.has {
			return api.ErrAgentLimit(plan, f.limit, 0, 1)
		}
	}
	return nil
}
