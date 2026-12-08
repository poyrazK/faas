package vmmdgrpc

// Desktop steps (ADR-20261124075005 amendment 23): a desktop_steps action
// runs several step actions in order as one action. Each step but the last
// runs as gregale-desktop act --wait, which waits for the screen to settle
// as the next action's round trip used to; the last runs as the action's
// own command, with its screenshot. The action stops at the first step that
// fails and answers, as JSON, how many steps ran, which failed and why,
// with the screen then.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

const (
	// desktopStepPause is the wait after a step on a desktop whose image
	// predates act --wait, in place of the settle wait.
	desktopStepPause = 300 * time.Millisecond
	// desktopStepOutputMax bounds each step's output in the answer.
	desktopStepOutputMax = 2048
	// desktopStepsShotTimeout bounds the screenshot after a failed step.
	desktopStepsShotTimeout = 10 * time.Second
)

// desktopStep is one step's commands: the move before a mouse press at a
// point, or nil, and its gregale-desktop command.
type desktopStep struct {
	move  []string
	inner []string
}

// desktopSteps checks a desktop_steps action's steps and returns each
// step's commands, or why they are refused.
func desktopSteps(d *vmmdpb.RunSandboxDesktopAction) ([]desktopStep, string) {
	steps := d.GetSteps()
	if len(steps) == 0 || len(steps) > api.SandboxDesktopActionStepsMax {
		return nil, fmt.Sprintf("steps needs 1 to %d steps", api.SandboxDesktopActionStepsMax)
	}
	typed := 0
	out := make([]desktopStep, 0, len(steps))
	for i, st := range steps {
		sd := st.GetDesktop()
		if !slices.Contains(api.SandboxDesktopStepKinds, st.GetKind()) || sd == nil || len(sd.GetSteps()) > 0 {
			return nil, fmt.Sprintf("step %d is not one of the step kinds", i+1)
		}
		inner, problem := desktopInnerCommand(st.GetKind(), st.GetText(), st.GetDirection(), sd)
		if problem != "" {
			return nil, fmt.Sprintf("step %d: %s", i+1, problem)
		}
		typed += utf8.RuneCountInString(st.GetText())
		move := desktopPointerMove(&vmmdpb.RunSandboxAction{Kind: st.GetKind(), Desktop: sd})
		out = append(out, desktopStep{move: move, inner: inner})
	}
	if typed > api.SandboxDesktopActionTypeMaxChars {
		return nil, fmt.Sprintf("steps type at most %d characters together", api.SandboxDesktopActionTypeMaxChars)
	}
	return out, ""
}

// desktopStepsAnswer is a desktop_steps action's output.
type desktopStepsAnswer struct {
	StepsDone   int                 `json:"steps_done"`
	FailedStep  int                 `json:"failed_step,omitempty"`
	Error       string              `json:"error,omitempty"`
	StepOutputs []desktopStepOutput `json:"step_outputs,omitempty"`
	// Output is the last step's.
	Output string `json:"output,omitempty"`
}

type desktopStepOutput struct {
	Step   int    `json:"step"`
	Output string `json:"output"`
}

// desktopStepsRun is how far a desktop_steps action's steps got.
type desktopStepsRun struct {
	answer   desktopStepsAnswer
	oldImage bool
}

// runDesktopSteps runs a desktop_steps action's steps but the last, then
// the last step's move, and returns the time left of the action's timeout
// for its own command and how far the steps got; or the action's end when
// a step failed.
func (s *Server) runDesktopSteps(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	timeout time.Duration, maxOutput int64) (time.Duration, *desktopStepsRun, *vmmdpb.RunSandboxEvent) {
	steps, problem := desktopSteps(a.GetDesktop())
	if problem != "" {
		return 0, nil, actionDone(a.GetActionId(), problem)
	}
	deadline := time.Now().Add(timeout)
	run := &desktopStepsRun{}
	last := len(steps) - 1
	for i, st := range steps {
		if st.move != nil {
			if why := runDesktopStepCommand(ctx, runner, wake, st.move, deadline, maxOutput, nil); why != "" {
				return 0, run, s.desktopStepFailed(ctx, runner, wake, a, run, i, why, deadline)
			}
		}
		if i == last {
			break
		}
		output := ""
		if why := runDesktopStepSettled(ctx, runner, wake, st.inner, deadline, maxOutput, run, &output); why != "" {
			return 0, run, s.desktopStepFailed(ctx, runner, wake, a, run, i, why, deadline)
		}
		run.answer.StepsDone = i + 1
		if output = strings.TrimSpace(output); output != "" {
			run.answer.StepOutputs = append(run.answer.StepOutputs, desktopStepOutput{Step: i + 1, Output: truncateUTF8(output, desktopStepOutputMax)})
		}
	}
	left := time.Until(deadline)
	if left <= 0 {
		return 0, run, s.desktopStepFailed(ctx, runner, wake, a, run, last, "the steps ran out of the action's time", deadline)
	}
	return left, run, nil
}

// runDesktopStepSettled runs one step's command as act --wait, so the
// screen settles before the next step, and answers why it failed, or "".
// A desktop whose image predates --wait refuses it with a usage error
// before running anything (gregale-desktop's exit 2; vmmd builds every
// command from validated fields, so no other usage error comes back from
// them); the command then runs alone, followed by desktopStepPause, and
// the action's later steps skip the --wait.
func runDesktopStepSettled(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, inner []string, deadline time.Time,
	maxOutput int64, run *desktopStepsRun, output *string) string {
	if !run.oldImage {
		wait := append([]string{sandboxDesktopCmd, "act", "--settle-ms", strconv.Itoa(api.SandboxDesktopSettleDefaultMS), "--wait", "--"}, inner...)
		var code int
		why := runDesktopStepCommand(ctx, runner, wake, wait, deadline, maxOutput, func(res fcvm.SandboxTaskResult) { code, *output = res.ExitCode, string(res.Output) })
		if why == "" || code != 2 {
			return why
		}
		run.oldImage = true
	}
	plain := append([]string{sandboxDesktopCmd}, inner...)
	if why := runDesktopStepCommand(ctx, runner, wake, plain, deadline, maxOutput, func(res fcvm.SandboxTaskResult) { *output = string(res.Output) }); why != "" {
		return why
	}
	select {
	case <-time.After(desktopStepPause):
		return ""
	case <-ctx.Done():
		return "the action was cancelled"
	}
}

// runDesktopStepCommand runs one of a step's commands within the action's
// deadline and answers why it failed, or "". got, when not nil, sees the
// command's result.
func runDesktopStepCommand(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, argv []string, deadline time.Time,
	maxOutput int64, got func(fcvm.SandboxTaskResult)) string {
	left := time.Until(deadline)
	if left <= 0 {
		return "the steps ran out of the action's time"
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, left, maxOutput)
	if err != nil {
		return err.Error()
	}
	if got != nil {
		got(res)
	}
	switch {
	case res.TimedOut:
		return "the steps ran out of the action's time"
	case res.ExitCode != 0 && len(strings.TrimSpace(string(res.Output))) > 0:
		return strings.TrimPrefix(strings.TrimSpace(string(res.Output)), "gregale-desktop: ")
	case res.ExitCode != 0:
		return fmt.Sprintf("it exited %d", res.ExitCode)
	}
	return ""
}

// desktopStepFailed is the end of a desktop_steps action whose step i
// failed for why: the answer, and the screen then when the action keeps a
// screenshot.
func (s *Server) desktopStepFailed(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	run *desktopStepsRun, i int, why string, deadline time.Time) *vmmdpb.RunSandboxEvent {
	run.answer.StepsDone, run.answer.FailedStep, run.answer.Error = i, i+1, why
	var shot int64
	if path, ok := sandboxScreenshotPath(a.GetActionId()); ok && a.GetScreenshot() {
		left := min(desktopStepsShotTimeout, max(time.Until(deadline), 0)+desktopStepsShotTimeout/2)
		argv := []string{sandboxDesktopCmd, "act", "--settle-ms", "0", "--screenshot", path}
		if res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, left, 1024); err == nil && res.ExitCode == 0 {
			shot = s.storeScreenshot(ctx, wake, a.GetActionId())
		}
		s.removeScreenshot(ctx, wake, a.GetActionId())
	}
	return desktopStepsDone(a.GetActionId(), 1, run.answer, shot)
}

// desktopStepsDone is a desktop_steps action's end with its answer.
func desktopStepsDone(id string, code int32, answer desktopStepsAnswer, shot int64) *vmmdpb.RunSandboxEvent {
	out, _ := json.Marshal(answer)
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
		ActionId: id, ExitCode: code, Output: out, ScreenshotBytes: shot}}}
}

// desktopStepsEnd is a desktop_steps action's end once its last step ran
// as the action's own command: all its steps done, or the last failed.
func (s *Server) desktopStepsEnd(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	run *desktopStepsRun, res fcvm.SandboxTaskResult, shot int64) *vmmdpb.RunSandboxEvent {
	steps := len(a.GetDesktop().GetSteps())
	output := strings.TrimSpace(string(res.Output))
	switch {
	case res.TimedOut:
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, "the steps ran out of the action's time", time.Now())
	case res.ExitCode != 0 && output != "":
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, strings.TrimPrefix(output, "gregale-desktop: "), time.Now())
	case res.ExitCode != 0:
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, fmt.Sprintf("it exited %d", res.ExitCode), time.Now())
	}
	run.answer.StepsDone, run.answer.Output = steps, truncateUTF8(output, desktopStepOutputMax)
	return desktopStepsDone(a.GetActionId(), 0, run.answer, shot)
}

// truncateUTF8 is s cut to at most n bytes on a rune boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
