// adr: 20261128180713 §2 — every new VM of a browser session loads its
// profile, a cold resume too; a restored or reattached one keeps its own.
package agentd

import (
	"testing"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestBootsNewBrowser(t *testing.T) {
	capture := &agentstore.SandboxCapture{StorageKey: "c"}
	for _, tc := range []struct {
		name  string
		claim agentstore.SandboxClaim
		want  bool
	}{
		{"fresh boot", agentstore.SandboxClaim{}, true},
		{"cold resume", agentstore.SandboxClaim{Resuming: true}, true},
		{"resume from capture", agentstore.SandboxClaim{Resuming: true, Resume: capture}, false},
		{"fork", agentstore.SandboxClaim{ForkOf: "src", Resume: capture}, false},
		{"reattach", agentstore.SandboxClaim{Reattach: &agentstore.SandboxPlacement{}}, false},
	} {
		if got := bootsNewBrowser(tc.claim); got != tc.want {
			t.Errorf("%s: bootsNewBrowser = %v, want %v", tc.name, got, tc.want)
		}
	}
}
