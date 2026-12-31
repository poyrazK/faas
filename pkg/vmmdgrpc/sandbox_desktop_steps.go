package vmmdgrpc

// Desktop steps (ADR-20261124075005 amendment 23): a desktop_steps action
// runs several step actions in order as one action. Each step but the last
// runs as gregale-desktop act --wait, which waits for the screen to settle
// as the next action's round trip used to; the last runs as the action's
// own command, with its screenshot. The action stops at the first step that
// fails and answers, as JSON, how many steps ran, which failed and why,
// with the screen then. A desktop_wait step runs no command: vmmd pauses
// for it (ADR-20261215080439 amendment 5), or has the guest say when the
// screen is quiet (amendment 11).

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

var (
	// desktopStepPause is the wait after a step on a desktop whose image
	// predates act --wait, in place of the settle wait.
	desktopStepPause = time.Duration(api.SandboxDesktopStepPauseMS) * time.Millisecond
	// desktopQuietWaitMin is the longest wait step that is slept through
	// rather than watched for a quiet screen.
	desktopQuietWaitMin = time.Duration(api.SandboxDesktopQuietWaitMinMS) * time.Millisecond
	// desktopStepOutputMax bounds each step's output, and the error, in the
	// answer.
	desktopStepOutputMax = api.SandboxDesktopStepOutputMaxBytes
	// desktopStepsShotTimeout bounds the screenshot after a failed step.
	desktopStepsShotTimeout = time.Duration(api.SandboxDesktopStepsShotTimeoutSec) * time.Second
)

// desktopStep is one step's commands: the move before a mouse press at a
// point, or nil, and its gregale-desktop command.
type desktopStep struct {
	move  []string
	inner []string
	// pause is a desktop_wait step's, which has no command.
	pause time.Duration
	wait  bool
	// untilQuiet ends the pause once the screen is quiet.
	untilQuiet bool
}

// desktopSteps checks a desktop_steps action's steps and returns each
// step's commands, or why they are refused.
func desktopSteps(d *vmmdpb.RunSandboxDesktopAction) ([]desktopStep, string) {
	steps := d.GetSteps()
	if len(steps) == 0 || len(steps) > api.SandboxDesktopActionStepsMax {
		return nil, fmt.Sprintf("steps needs 1 to %d steps", api.SandboxDesktopActionStepsMax)
	}
	typed := 0
	var waits time.Duration
	out := make([]desktopStep, 0, len(steps))
	for i, st := range steps {
		sd := st.GetDesktop()
		if st.GetKind() == api.SandboxDesktopStepWait {
			// settle_ms carries the pause.
			if sd == nil || len(sd.GetSteps()) > 0 || sd.GetSettleMs() < 0 {
				return nil, fmt.Sprintf("step %d: a wait needs its time", i+1)
			}
			pause := time.Duration(sd.GetSettleMs()) * time.Millisecond
			waits += pause
			out = append(out, desktopStep{pause: pause, wait: true, untilQuiet: sd.GetUntilQuiet()})
			continue
		}
		if !slices.Contains(api.SandboxDesktopStepKinds, st.GetKind()) || sd == nil || len(sd.GetSteps()) > 0 {
			return nil, fmt.Sprintf("step %d is not one of the step kinds", i+1)
		}
		inner, problem := desktopInnerCommand(st.GetKind(), st.GetText(), st.GetDirection(), sd)
		if problem != "" {
			return nil, fmt.Sprintf("step %d: %s", i+1, problem)
		}
		if st.GetKind() != "desktop_click" {
			// A click's text is what it looks for (amendment 25).
			typed += utf8.RuneCountInString(st.GetText())
		}
		move := desktopPointerMove(&vmmdpb.RunSandboxAction{Kind: st.GetKind(), Desktop: sd})
		out = append(out, desktopStep{move: move, inner: inner})
	}
	if typed > api.SandboxDesktopActionTypeMaxChars {
		return nil, fmt.Sprintf("steps type at most %d characters together", api.SandboxDesktopActionTypeMaxChars)
	}
	if waits > time.Duration(api.SandboxDesktopStepsWaitMaxMS)*time.Millisecond {
		return nil, fmt.Sprintf("steps wait at most %d ms together", api.SandboxDesktopStepsWaitMaxMS)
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
	// Truncated is whether an output or the error was cut: the guest's
	// output past the action's max_output_bytes, one past
	// desktopStepOutputMax, or step outputs dropped to keep the answer
	// within max_output_bytes.
	Truncated bool `json:"truncated,omitempty"`
}

// cut is s cut to desktopStepOutputMax, marking the answer truncated when
// it was.
func (a *desktopStepsAnswer) cut(s string) string {
	t := truncateUTF8(s, desktopStepOutputMax)
	if len(t) < len(s) {
		a.Truncated = true
	}
	return t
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
		if st.wait {
			// As the last step it is followed by the action's screenshot.
			pause := pauseDesktopSteps
			if st.untilQuiet && st.pause > desktopQuietWaitMin {
				pause = func(ctx context.Context, d time.Duration, deadline time.Time) string {
					return pauseDesktopStepsUntilQuiet(ctx, runner, wake, d, deadline)
				}
			}
			if why := pause(ctx, st.pause, deadline); why != "" {
				return 0, run, s.desktopStepFailed(ctx, runner, wake, a, run, i, why, deadline)
			}
			if i < last {
				run.answer.StepsDone = i + 1
			}
			continue
		}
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
			run.answer.StepOutputs = append(run.answer.StepOutputs, desktopStepOutput{Step: i + 1, Output: run.answer.cut(output)})
		}
	}
	left := time.Until(deadline)
	if left <= 0 {
		return 0, run, s.desktopStepFailed(ctx, runner, wake, a, run, last, "the steps ran out of the action's time", deadline)
	}
	return left, run, nil
}

// pauseDesktopSteps is a wait step within the action's deadline; it answers
// why it failed, or "".
func pauseDesktopSteps(ctx context.Context, d time.Duration, deadline time.Time) string {
	if d >= time.Until(deadline) {
		return "the steps ran out of the action's time"
	}
	select {
	case <-time.After(d):
		return ""
	case <-ctx.Done():
		return "the action was cancelled"
	}
}

// pauseDesktopStepsUntilQuiet is a wait step that ends once the screen has
// stopped changing, d at most (ADR-20261215080439 amendment 11): the guest's
// wait-quiet watches it. A desktop whose image predates the command, or
// whose guest could not run it, waits out the rest of d instead, so this
// never fails where pauseDesktopSteps would not.
func pauseDesktopStepsUntilQuiet(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, d time.Duration, deadline time.Time) string {
	if d >= time.Until(deadline) {
		return "the steps ran out of the action's time"
	}
	end := time.Now().Add(d)
	argv := []string{sandboxDesktopCmd, "wait-quiet", "--max-ms", strconv.FormatInt(d.Milliseconds(), 10)}
	// Its own connect time: a guest too busy to accept must not use up what
	// the action's screenshot needs.
	quietCtx := fcvm.WithSandboxConnectWithin(ctx, desktopQuietWaitMin)
	res, err := runner.RunSandboxTask(quietCtx, wake.Instance, wake.SandboxID, argv, d, 1024)
	if err == nil && !res.TimedOut && res.ExitCode == 0 {
		return ""
	}
	return pauseDesktopSteps(ctx, max(time.Until(end), 0), deadline)
}

// runDesktopStepSettled runs one step's command as act --wait, so the
// screen settles before the next step, and answers why it failed, or "".
// A desktop whose image predates --wait refuses it with a usage error
// before running anything (gregale-desktop's exit 2). A step's own usage
// error (a point off the screen, a program not installed, a stale ref)
// exits 2 as well, so an exit 2 counts as the old image only when a bare
// act --wait, which runs nothing, exits 2 too
// (desktopImagePredatesWait). On the old image the command then runs
// alone, followed by desktopStepPause, and the action's later steps skip
// the --wait.
func runDesktopStepSettled(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, inner []string, deadline time.Time,
	maxOutput int64, run *desktopStepsRun, output *string) string {
	got := func(res fcvm.SandboxTaskResult) {
		*output = string(res.Output)
		if res.Truncated {
			run.answer.Truncated = true
		}
	}
	if !run.oldImage {
		wait := append([]string{sandboxDesktopCmd, "act", "--settle-ms", strconv.Itoa(api.SandboxDesktopSettleDefaultMS), "--wait", "--"}, inner...)
		var code int
		why := runDesktopStepCommand(ctx, runner, wake, wait, deadline, maxOutput, func(res fcvm.SandboxTaskResult) { code = res.ExitCode; got(res) })
		if why == "" || code != 2 || !desktopImagePredatesWait(ctx, runner, wake, deadline) {
			return why
		}
		run.oldImage = true
	}
	plain := append([]string{sandboxDesktopCmd}, inner...)
	if why := runDesktopStepCommand(ctx, runner, wake, plain, deadline, maxOutput, got); why != "" {
		return why
	}
	select {
	case <-time.After(desktopStepPause):
		return ""
	case <-ctx.Done():
		return "the action was cancelled"
	}
}

// desktopImagePredatesWait is whether the desktop's gregale-desktop is one
// without act --wait: a bare act --settle-ms 0 --wait runs no command and
// takes no screenshot, so an image with --wait exits 0 and one without it
// refuses the flag with exit 2.
func desktopImagePredatesWait(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, deadline time.Time) bool {
	left := time.Until(deadline)
	if left <= 0 {
		return false
	}
	argv := []string{sandboxDesktopCmd, "act", "--settle-ms", "0", "--wait"}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, min(left, desktopStepsShotTimeout), 1024)
	return err == nil && !res.TimedOut && res.ExitCode == 2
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
	case res.ExitCode != 0 && stepFailure(res) != "":
		return strings.TrimPrefix(stepFailure(res), sandboxDesktopCmd+": ")
	case res.ExitCode != 0:
		return fmt.Sprintf("it exited %d", res.ExitCode)
	}
	return ""
}

// stepFailure is a failed step's output, or why from its standard error
// (actionOutput); the answer cuts it to desktopStepOutputMax.
func stepFailure(res fcvm.SandboxTaskResult) string {
	out, _ := actionOutput(res, 0)
	return strings.TrimSpace(string(out))
}

// desktopStepFailed is the end of a desktop_steps action whose step i
// failed for why: the answer, and the screen then when the action keeps a
// screenshot.
func (s *Server) desktopStepFailed(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	run *desktopStepsRun, i int, why string, deadline time.Time) *vmmdpb.RunSandboxEvent {
	run.answer.StepsDone, run.answer.FailedStep, run.answer.Error = i, i+1, run.answer.cut(why)
	var shot int64
	if path, ok := sandboxScreenshotPath(a.GetActionId()); ok && a.GetScreenshot() {
		left := min(desktopStepsShotTimeout, max(time.Until(deadline), 0)+desktopStepsShotTimeout/2)
		argv := []string{sandboxDesktopCmd, "act", "--settle-ms", "0", "--screenshot", path}
		if res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, left, 1024); err == nil && res.ExitCode == 0 {
			shot = s.storeScreenshot(ctx, wake, a.GetActionId())
		}
		s.removeScreenshot(ctx, wake, a.GetActionId())
	}
	return desktopStepsDone(a.GetActionId(), 1, run.answer, shot, a.GetMaxOutputBytes())
}

// desktopStepsDone is a desktop_steps action's end with its answer, kept
// within the action's max_output_bytes as one command's output is: the
// last step outputs go first, then the last step's output, then the error
// is cut.
func desktopStepsDone(id string, code int32, answer desktopStepsAnswer, shot, maxOutput int64) *vmmdpb.RunSandboxEvent {
	out, _ := json.Marshal(answer)
	for maxOutput > 0 && int64(len(out)) > maxOutput {
		answer.Truncated = true
		switch n := len(answer.StepOutputs); {
		case n > 0:
			answer.StepOutputs = answer.StepOutputs[:n-1]
		case answer.Output != "":
			answer.Output = ""
		case answer.Error != "":
			answer.Error = truncateUTF8(answer.Error, len(answer.Error)/2)
		}
		if next, _ := json.Marshal(answer); len(next) < len(out) {
			out = next
		} else {
			break
		}
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
		ActionId: id, ExitCode: code, Output: out, ScreenshotBytes: shot}}}
}

// desktopStepsEnd is a desktop_steps action's end once its last step ran
// as the action's own command: all its steps done, or the last failed.
func (s *Server) desktopStepsEnd(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	run *desktopStepsRun, res fcvm.SandboxTaskResult, shot int64) *vmmdpb.RunSandboxEvent {
	steps := len(a.GetDesktop().GetSteps())
	output := stepFailure(res)
	if res.ExitCode == 0 {
		output = strings.TrimSpace(string(res.Output))
	}
	switch {
	case res.TimedOut:
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, "the steps ran out of the action's time", time.Now())
	case res.ExitCode != 0 && output != "":
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, strings.TrimPrefix(output, "gregale-desktop: "), time.Now())
	case res.ExitCode != 0:
		return s.desktopStepFailed(ctx, runner, wake, a, run, steps-1, fmt.Sprintf("it exited %d", res.ExitCode), time.Now())
	}
	if res.Truncated {
		run.answer.Truncated = true
	}
	run.answer.StepsDone, run.answer.Output = steps, run.answer.cut(output)
	return desktopStepsDone(a.GetActionId(), 0, run.answer, shot, a.GetMaxOutputBytes())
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
