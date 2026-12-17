package outbound

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// gregale_desktop on the capability gateway (ADR-20261027090016 amendment
// 4, rollout step 5): a Linux desktop the run opens and drives one mouse
// or keyboard action per call. apid admits the session and each action, as
// for gregale_browser. A run holds no credential that reads a screenshot
// URL, so the gateway reads the action's screenshot from apid, under the
// run's lease, and hands it to the run as a picture in the tool's result.

// AgentToolScreenshots reads the screenshot an action of a session the run
// opened with gregale_desktop kept, as a JPEG. A refusal the agent can act
// on is problem; err is the gateway's own fault.
type AgentToolScreenshots interface {
	RunScreenshot(ctx context.Context, req api.AgentRunScreenshotRequest) (jpeg []byte, problem *api.Problem, err error)
}

// AgentToolDesktop is the gateway's gregale_desktop, as the agent tool
// catalog declares it for the gateway.
type AgentToolDesktop struct {
	// On is FAAS_OUTBOUND_AGENT_TOOL_DESKTOP. Off, the tool is never listed.
	On      bool
	Apid    AgentToolAdmitter
	Actions AgentToolActions
	Shots   AgentToolScreenshots
	// Poll is the longest the tool waits between reads of the action; zero
	// means AgentCapabilityResultPollMillis.
	Poll time.Duration
}

var desktopDeclaration = agenttools.DesktopGateway()

func (t *AgentToolDesktop) Name() string        { return desktopDeclaration.Name }
func (t *AgentToolDesktop) Description() string { return desktopDeclaration.Description }
func (t *AgentToolDesktop) InputSchema() map[string]any {
	return agenttools.DesktopGateway().InputSchema
}
func (t *AgentToolDesktop) Enabled() bool {
	return t != nil && t.On && t.Apid != nil && t.Actions != nil && t.Shots != nil
}

// CallTimeout is the plan's task timeout: it covers a desktop's start and
// one action.
func (t *AgentToolDesktop) CallTimeout(plan api.Plan) time.Duration {
	return time.Duration(api.SandboxTaskTimeoutSec[plan.PlanIndex()]) * time.Second
}

// Call is CallImage without the picture.
func (t *AgentToolDesktop) Call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, bool, error) {
	text, _, isError, err := t.CallImage(ctx, run, args)
	return text, isError, err
}

// CallImage admits the action through apid, waits for it and returns what
// it left, with the screen after it as a JPEG. A screenshot that cannot be
// read does not fail the action: the result says so in screenshot_error.
func (t *AgentToolDesktop) CallImage(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, *CapabilityImage, bool, error) {
	out, err := agentSessionCall{name: t.Name(), apid: t.Apid, actions: t.Actions, poll: t.Poll,
		late: "Take a screenshot to see the screen"}.call(ctx, run, args)
	if err != nil {
		return "", nil, false, err
	}
	shot := api.AgentRunScreenshotRequest{Run: agentToolCaller(run), SandboxID: out.admitted.SandboxID}
	switch {
	case out.end != nil:
		result, fit := agenttools.DesktopEnd(*out.end)
		var image *CapabilityImage
		if out.end.ScreenshotBytes > 0 {
			shot.Seq, shot.Fit = out.end.Seq, fit
			image, result.ScreenshotError = t.shot(ctx, shot)
		}
		return fitAgentToolResult(result, agenttools.DesktopResult.Shorter, api.AgentCapabilityResultMaxBytes), image, result.Error != "", nil
	case out.answered && out.admitted.Crop != "":
		// zoom: a region of a screenshot the session already kept.
		shot.Seq, shot.Crop = out.admitted.ActionSeq, out.admitted.Crop
		image, problem := t.shot(ctx, shot)
		if image == nil {
			return t.Name() + ": " + problem + "; take a screenshot, then zoom", nil, true, nil
		}
		return out.text, image, false, nil
	}
	return out.text, nil, out.isError, nil
}

// shot reads a screenshot for the result, or says why the result has none.
// The reason never carries apid's words about the request, which holds the
// run's lease.
func (t *AgentToolDesktop) shot(ctx context.Context, req api.AgentRunScreenshotRequest) (*CapabilityImage, string) {
	jpeg, problem, err := t.Shots.RunScreenshot(ctx, req)
	switch {
	case err != nil:
		return nil, "the screenshot could not be read"
	case problem != nil && problem.Status == http.StatusRequestEntityTooLarge:
		return nil, problem.Detail
	case problem != nil || len(jpeg) == 0:
		return nil, "the screenshot was not kept, or is past its retention"
	}
	return &CapabilityImage{MIMEType: "image/jpeg", Data: jpeg}, ""
}

var (
	_ CatalogCapabilityTool = (*AgentToolDesktop)(nil)
	_ ImageCapabilityTool   = (*AgentToolDesktop)(nil)
)
