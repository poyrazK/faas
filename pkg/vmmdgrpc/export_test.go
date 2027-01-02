package vmmdgrpc

import (
	"context"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// SessionActionCommand is the guest command an action runs in the session
// wake starts, or why it is refused.
func SessionActionCommand(a *vmmdpb.RunSandboxAction, wake fcvm.SandboxWakeRequest) ([]string, string) {
	argv, _, _, problem := sessionActionCommand(a, wake)
	return argv, problem
}

// DesktopPointerMove is the move vmmd runs before a mouse_down or mouse_up
// with a point.
var DesktopPointerMove = desktopPointerMove

// RunDesktopPointerMove runs the move before a press at a point and returns
// the time left for the press, or the action's end.
func RunDesktopPointerMove(ctx context.Context, run func(argv []string, timeout time.Duration) (fcvm.SandboxTaskResult, error),
	a *vmmdpb.RunSandboxAction, timeout time.Duration) (time.Duration, *vmmdpb.RunSandboxEvent) {
	return runDesktopPointerMove(ctx, runnerFunc(run), fcvm.SandboxWakeRequest{}, a, timeout, 4096)
}

// RunDesktopSteps runs a desktop_steps action as sandboxActionEnd does,
// without storing screenshots: its steps but the last, then its own
// command, and answers its end.
func RunDesktopSteps(ctx context.Context, run func(argv []string, timeout time.Duration) (fcvm.SandboxTaskResult, error),
	a *vmmdpb.RunSandboxAction) *vmmdpb.RunSandboxEvent {
	s, r, wake := &Server{}, runnerFunc(run), fcvm.SandboxWakeRequest{}
	argv, timeout, _, problem := sandboxDesktopActionCommand(a, api.PlanPro)
	if problem != "" {
		return actionDone(a.GetActionId(), problem)
	}
	left, steps, done := s.runDesktopSteps(ctx, r, wake, a, timeout, 4096)
	if done != nil {
		return done
	}
	res, err := r.RunSandboxTask(ctx, "", "", argv, left, 4096)
	if err != nil {
		return actionDone(a.GetActionId(), err.Error())
	}
	return s.desktopStepsEnd(ctx, r, wake, a, steps, res, 0)
}

type runnerFunc func(argv []string, timeout time.Duration) (fcvm.SandboxTaskResult, error)

func (f runnerFunc) RunSandboxTask(_ context.Context, _, _ string, argv []string, timeout time.Duration, _ int64) (fcvm.SandboxTaskResult, error) {
	return f(argv, timeout)
}

// RecordOnArgs is the record-on command for a start's recording.
var RecordOnArgs = recordOnArgs

// RecorderCmd is the guest command that records a session.
var RecorderCmd = recorderCmd

// WithActionID adds --action-id to an action's command.
var WithActionID = withActionID

// WithSandboxUsageEvery shortens how often RunSandbox reports a session's
// usage, for tests.
func (s *Server) WithSandboxUsageEvery(d time.Duration) *Server {
	s.sandboxUsageEvery = d
	return s
}

// WithSandboxReattachGrace shortens how long a detached session VM waits
// for a reattach, for tests.
func (s *Server) WithSandboxReattachGrace(d time.Duration) *Server {
	s.sandboxReattachGrace = d
	return s
}

// ActionOutput is a session action's output with its standard error as the
// failure text, for its test.
var ActionOutput = actionOutput

// AddSandboxUsage is an adopted session's usage record: base, then more.
func AddSandboxUsage(base, more fcvm.AgentRunUsage) fcvm.AgentRunUsage { return addUsage(base, more) }

// SandboxCompressPasses is the bound on a frozen session's extra passes.
const SandboxCompressPasses = sandboxCompressPasses

// SetSandboxFinishCompressEvery shortens the gap between those passes and
// returns the function that restores it.
func SetSandboxFinishCompressEvery(d time.Duration) (restore func()) {
	prev := sandboxFinishCompressEvery
	sandboxFinishCompressEvery = d
	return func() { sandboxFinishCompressEvery = prev }
}

// TakeVolumeWrite is a file write's wait for the one before it.
func (s *Server) TakeVolumeWrite(ctx context.Context) (func(), error) { return s.takeVolumeWrite(ctx) }

// SandboxTraffic is a session's traffic reporting, for its delivery test.
type SandboxTraffic = sandboxTraffic

// SendSandboxTraffic sends b's report as a session's stream does.
func SendSandboxTraffic(t *SandboxTraffic, stream vmmdpb.Vmmd_RunSandboxServer, b agentproxy.TrafficBatch) error {
	return t.send(stream, b)
}
