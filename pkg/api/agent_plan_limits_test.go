// adr: 20261226180000
package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The limits that follow an account's concurrent runs and sessions, and its
// memory for them, agree on every plan.
func TestAgentPlanLimitsAgree(t *testing.T) {
	for _, plan := range api.Plans {
		i := plan.PlanIndex()
		live, memory := api.AgentRunConcurrentPerAccount[i], api.AgentRunMemoryMBPerAccount[i]
		if got := api.SandboxBatchCreateMax[i]; got != live {
			t.Errorf("%s: a batch of %d, but %d live", plan, got, live)
		}
		if got, want := api.AgentConnectionSandboxesMax[i], live+api.AgentRunQueuedPerAccount[i]; got != want {
			t.Errorf("%s: connection ceiling %d, want live + queued = %d", plan, got, want)
		}
		if largest := max(api.AgentRunRAMMBMax[i], api.SandboxPersistentRAMMBMax[i]); memory < largest {
			t.Errorf("%s: %d MB of memory does not hold one VM of %d MB", plan, memory, largest)
		}
		if pace := api.SandboxCreatesPerMinute[i]; pace < api.SandboxBatchCreateMax[i] || pace < api.SandboxForkMax[i] {
			t.Errorf("%s: a pace of %d a minute refuses a batch of %d or a fork of %d outright", plan, pace, api.SandboxBatchCreateMax[i], api.SandboxForkMax[i])
		}
		if memory < live*1024 {
			t.Errorf("%s: %d MB of memory does not hold %d VMs of 1 GB", plan, memory, live)
		}
	}
}
