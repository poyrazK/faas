// adr: 20261209153953 amendment 1 — a live session closed for its key or
// budget ends with apid's reason; any other requested close is "closed".
package agentd_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCloseOutcome(t *testing.T) {
	for _, tc := range []struct {
		name          string
		lease         agentstore.SandboxLease
		code, message string
	}{
		{"ordinary close", agentstore.SandboxLease{CloseRequested: true}, "closed", ""},
		{"revoked key", agentstore.SandboxLease{CloseRequested: true, CloseCode: agentstore.SandboxOutcomeKeyRevoked, CloseMessage: "revoked"},
			agentstore.SandboxOutcomeKeyRevoked, "revoked"},
		{"budget", agentstore.SandboxLease{CloseRequested: true, CloseCode: agentstore.SandboxOutcomeBudgetExceeded, CloseMessage: "over"},
			agentstore.SandboxOutcomeBudgetExceeded, "over"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, msg := agentd.CloseOutcome(tc.lease); code != tc.code || msg != tc.message {
				t.Fatalf("outcome = %q %q, want %q %q", code, msg, tc.code, tc.message)
			}
		})
	}
}
