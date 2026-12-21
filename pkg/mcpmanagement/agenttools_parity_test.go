package mcpmanagement

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
)

// TestSandboxToolsetRunsTheCatalogsActions is the hosted door's half of
// amendment 4's parity test (ADR-20261027090016): every hosted tool the
// catalog names as running one of its actions is registered, in the sandbox
// toolset. pkg/agenttools' TestEveryDoorOffersOrExcludesEveryAction checks
// that each catalog action is either named or excluded with a reason.
func TestSandboxToolsetRunsTheCatalogsActions(t *testing.T) {
	listed := toolNamesOf(toolsetCatalog(t, nil))
	for _, name := range agenttools.HostedMCPTools() {
		if !slices.Contains(listed, name) {
			t.Errorf("the catalog says %s runs a catalog action, but no connection registers it", name)
		}
		if set := toolsetOf[name]; set != ToolsetSandbox {
			t.Errorf("%s is in toolset %q, want %q", name, set, ToolsetSandbox)
		}
	}
}
