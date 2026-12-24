package imaged

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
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

// adr: 20261223120000 §6 — a release waits while an image is built and fails
// on one that cannot be used.
func TestAgentImageVerdict(t *testing.T) {
	c := func(state agentstore.ImageState) agentstore.DeploymentImage {
		return agentstore.DeploymentImage{Agent: "triage", State: state, Error: "exit 1"}
	}
	for name, tc := range map[string]struct {
		images   []agentstore.DeploymentImage
		building int
		failure  string
	}{
		"no images":        {},
		"ready":            {images: []agentstore.DeploymentImage{c(agentstore.ImageReady)}},
		"building":         {images: []agentstore.DeploymentImage{c(agentstore.ImageReady), c(agentstore.ImageBuilding)}, building: 1},
		"failed":           {images: []agentstore.DeploymentImage{c(agentstore.ImageBuilding), c(agentstore.ImageFailed)}, building: 1, failure: "triage: exit 1"},
		"no longer stored": {images: []agentstore.DeploymentImage{c(agentstore.ImageMissing)}, failure: "deploy the source again"},
	} {
		t.Run(name, func(t *testing.T) {
			building, failure := agentImageVerdict(tc.images)
			if building != tc.building || (failure == "") != (tc.failure == "") || !strings.Contains(failure, tc.failure) {
				t.Fatalf("got %d %q", building, failure)
			}
		})
	}
}
