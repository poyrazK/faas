package agentd

import (
	"testing"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ADR-20261218142233 §5: a disk-only start that restored its capture's
// memory (an old node) is refused; a cold boot, or a reattach, is not.
func TestDiskOnlyRestored(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		claim  agentstore.SandboxClaim
		method string
		want   bool
	}{
		{name: "disk only restored", claim: agentstore.SandboxClaim{DiskOnly: true}, method: vmmdWakeRestore, want: true},
		{name: "disk only cold", claim: agentstore.SandboxClaim{DiskOnly: true}, method: "WAKE_COLD_BOOT"},
		{name: "reattach", claim: agentstore.SandboxClaim{DiskOnly: true, Reattach: &agentstore.SandboxPlacement{}}, method: vmmdWakeRestore},
		{name: "fork restored", claim: agentstore.SandboxClaim{ForkOf: "src"}, method: vmmdWakeRestore},
	} {
		if got := diskOnlyRestored(tc.claim, tc.method); got != tc.want {
			t.Errorf("%s: diskOnlyRestored = %v, want %v", tc.name, got, tc.want)
		}
	}
}
