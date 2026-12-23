package imaged

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// AgentTestStore queues the test cases of the hosted agents a deployment
// pins and reports their states; *agents.Store implements it.
type AgentTestStore interface {
	QueueReleaseTests(ctx context.Context, deploymentID string) ([]api.DeploymentAgentTest, error)
}

// WithAgentTests makes an activation wait for the test cases of its agents
// (ADR-20261223120000 §5).
func (h *Handler) WithAgentTests(store AgentTestStore) *Handler {
	h.agentTests = store
	return h
}

// gateAgentTests holds the activation while cases run, and fails the
// deployment when a required one did not pass. apid runs the cases, so an
// activation that waits holds nothing.
func (h *Handler) gateAgentTests(ctx context.Context, dep state.Deployment) (stop bool, err error) {
	if h.agentTests == nil || dep.Status == state.DeployLive || dep.Status.IsTerminal() {
		return false, nil
	}
	tests, err := h.agentTests.QueueReleaseTests(ctx, dep.ID)
	if err != nil {
		return true, fmt.Errorf("imaged: queue agent tests: %w", err)
	}
	pending, code, detail := agentTestVerdict(tests)
	if code == "" && pending > 0 {
		return true, &db.DeferredNotificationError{Cause: fmt.Errorf("%d agent tests are not finished", pending), Delay: api.AgentTestGatePoll}
	}
	if code == "" {
		return false, nil
	}
	if _, err := h.store.SetDeploymentFailed(ctx, dep.ID, code, detail); err != nil {
		return true, fmt.Errorf("imaged: fail deployment on agent tests: %w", err)
	}
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
	return true, nil
}

// agentTestVerdict counts the unfinished required cases. A required case
// that failed decides at once; one that could not run decides only when
// nothing else is left, so a real failure is reported first.
func agentTestVerdict(tests []api.DeploymentAgentTest) (pending int, code, detail string) {
	var failed, unavailable []string
	for _, t := range tests {
		if t.Advisory {
			continue
		}
		line := fmt.Sprintf("%s/%s: %s", t.Agent, t.Name, t.Detail)
		switch t.State {
		case api.AgentTestPassed:
		case api.AgentTestFailed:
			failed = append(failed, line)
		case api.AgentTestUnavailable:
			unavailable = append(unavailable, line)
		default:
			pending++
		}
	}
	switch {
	case len(failed) > 0:
		return pending, api.CodeAgentTestsFailed, "agent tests failed: " + strings.Join(failed, "; ")
	case len(unavailable) > 0 && pending == 0:
		return pending, api.CodeAgentTestsUnavailable, "agent tests could not run: " + strings.Join(unavailable, "; ")
	}
	return pending, "", ""
}
