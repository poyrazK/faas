package imaged

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentTestVerdict(t *testing.T) {
	c := func(state string, advisory bool) api.DeploymentAgentTest {
		return api.DeploymentAgentTest{Agent: "triage", Name: "refund", State: state, Advisory: advisory, Detail: "why"}
	}
	for name, tc := range map[string]struct {
		tests   []api.DeploymentAgentTest
		pending int
		code    string
	}{
		"no cases":                     {},
		"passed":                       {tests: []api.DeploymentAgentTest{c(api.AgentTestPassed, false)}},
		"running":                      {tests: []api.DeploymentAgentTest{c(api.AgentTestPassed, false), c(api.AgentTestRunning, false)}, pending: 1},
		"advisory never holds":         {tests: []api.DeploymentAgentTest{c(api.AgentTestPending, true), c(api.AgentTestFailed, true)}},
		"a failure decides at once":    {tests: []api.DeploymentAgentTest{c(api.AgentTestFailed, false), c(api.AgentTestPending, false)}, pending: 1, code: api.CodeAgentTestsFailed},
		"unavailable waits for others": {tests: []api.DeploymentAgentTest{c(api.AgentTestUnavailable, false), c(api.AgentTestPending, false)}, pending: 1},
		"unavailable blocks":           {tests: []api.DeploymentAgentTest{c(api.AgentTestUnavailable, false)}, code: api.CodeAgentTestsUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			pending, code, detail := agentTestVerdict(tc.tests)
			if pending != tc.pending || code != tc.code || (code != "") != (detail != "") {
				t.Fatalf("got %d %q %q", pending, code, detail)
			}
		})
	}
}
