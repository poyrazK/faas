package imaged

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// AgentTestStore reports the images of the hosted agents a deployment pins,
// and queues their test cases; *agents.Store implements it.
type AgentTestStore interface {
	DeploymentImages(ctx context.Context, deploymentID string) ([]agentstore.DeploymentImage, error)
	QueueReleaseTests(ctx context.Context, deploymentID string) ([]api.DeploymentAgentTest, error)
}

// WithAgentTests makes an activation wait for the images and the test cases of
// its agents (ADR-20261223120000 §5, §6).
func (h *Handler) WithAgentTests(store AgentTestStore) *Handler {
	h.agentTests = store
	return h
}

// gateAgentTests holds the activation while images are built and cases run,
// and fails the deployment when an image could not be built or a required
// case did not pass. builderd builds the images and apid runs the cases, so an
// activation that waits holds nothing.
func (h *Handler) gateAgentTests(ctx context.Context, dep state.Deployment) (stop bool, err error) {
	if h.agentTests == nil || dep.Status == state.DeployLive || dep.Status.IsTerminal() {
		return false, nil
	}
	images, err := h.agentTests.DeploymentImages(ctx, dep.ID)
	if err != nil {
		return true, fmt.Errorf("imaged: read agent images: %w", err)
	}
	building, failure := agentImageVerdict(images)
	if failure != "" {
		return true, h.failOnAgents(ctx, dep, api.CodeAgentImageFailed, failure)
	}
	if building > 0 {
		return true, &db.DeferredNotificationError{Cause: fmt.Errorf("%d agent images are not built", building), Delay: api.AgentTestGatePoll}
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
	return true, h.failOnAgents(ctx, dep, code, detail)
}

func (h *Handler) failOnAgents(ctx context.Context, dep state.Deployment, code, detail string) error {
	if _, err := h.store.SetDeploymentFailed(ctx, dep.ID, code, detail); err != nil {
		return fmt.Errorf("imaged: fail deployment on its agents: %w", err)
	}
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
	return nil
}

// agentImageVerdict counts the images that are being built and describes the
// ones that cannot be used.
func agentImageVerdict(images []agentstore.DeploymentImage) (building int, failure string) {
	var failed []string
	for _, i := range images {
		switch i.State {
		case agentstore.ImageReady:
		case agentstore.ImageBuilding:
			building++
		case agentstore.ImageFailed:
			failed = append(failed, fmt.Sprintf("%s: %s", i.Agent, i.Error))
		default:
			failed = append(failed, i.Agent+": the image is not stored; deploy the source again")
		}
	}
	if len(failed) == 0 {
		return building, ""
	}
	return building, "agent images could not be built: " + strings.Join(failed, "; ")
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
