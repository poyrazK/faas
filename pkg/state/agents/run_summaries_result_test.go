package agents_test

// adr: 20270101112000

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentRunResult(t *testing.T) {
	for _, tc := range []struct {
		state, code    string
		exited         bool
		result, reason string
	}{
		{"succeeded", "", true, api.RunResultSucceeded, ""},
		{"cancelled", "", false, api.RunResultStopped, ""},
		{"timed_out", "", true, api.RunResultFailed, api.RunFailureTimeout},
		{"out_of_memory", "", true, api.RunResultFailed, api.RunFailureOutOfMemory},
		{"failed", "", true, api.RunResultFailed, api.RunFailureCommand},
		{"failed", "lease_lost", false, api.RunResultFailed, api.RunFailurePlatform},
		{"failed", "checkout_failed", false, api.RunResultFailed, api.RunFailureSetup},
		{"failed", api.AgentOutcomeBudgetExhausted, true, api.RunResultFailed, api.RunFailureLimit},
		{"failed", api.AgentOutcomeCheckFailedCode, true, api.RunResultFailed, api.RunFailureCheck},
		{"failed", api.AgentOutcomeCheckUnavailableCode, true, api.RunResultFailed, api.RunFailurePlatform},
		{"failed", "invalid_result", true, api.RunResultFailed, api.RunFailureCheck},
		{"failed", "invalid_result", false, api.RunResultFailed, api.RunFailurePlatform},
		{"failed", "tenant_suspended", false, api.RunResultStopped, ""},
		{"failed", "delivery_failed", true, api.RunResultFailed, api.RunFailureOther},
		{"failed", "a_code_added_later", true, api.RunResultFailed, api.RunFailurePlatform},
	} {
		if result, reason := agents.AgentRunResult(tc.state, tc.code, tc.exited); result != tc.result || reason != tc.reason {
			t.Errorf("%s %q exited=%v: %s %q, want %s %q", tc.state, tc.code, tc.exited, result, reason, tc.result, tc.reason)
		}
	}
}

func TestSandboxResult(t *testing.T) {
	for _, tc := range []struct{ state, code, result, reason string }{
		{"closed", "closed", api.RunResultUnknown, ""},
		{"expired", "lifetime", api.RunResultUnknown, ""},
		{"closed", "task_done", api.RunResultSucceeded, ""},
		{"closed", "task_failed", api.RunResultFailed, api.RunFailureCommand},
		{"failed", "vm_lost", api.RunResultFailed, api.RunFailurePlatform},
		{"failed", "image_unavailable", api.RunResultFailed, api.RunFailureSetup},
		{"closed", agents.SandboxOutcomeSpendCapReached, api.RunResultStopped, ""},
		{"failed", "a_code_added_later", api.RunResultFailed, api.RunFailureOther},
	} {
		if result, reason := agents.SandboxResult(tc.state, tc.code); result != tc.result || reason != tc.reason {
			t.Errorf("%s %q: %s %q, want %s %q", tc.state, tc.code, result, reason, tc.result, tc.reason)
		}
	}
}
