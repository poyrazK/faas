package mcpmanagement

// Steps (ADR-20261124075005 amendment 23): one act call runs several
// actions in order. An agent that planned a sequence from one screenshot
// (click a field, type, press tab, type) sent each as its own call with
// screenshot false; those blind calls were 42% of the hard-task eval's
// calls, a model turn each. Each step but the last runs as
// gregale-desktop act --wait, which waits for the screen to settle as the
// next call's round trip used to; the last runs as one action does and the
// call answers with the screen after it. The call stops at the first step
// that fails and answers which, why and the screen then.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// desktopStepPause is the wait after a step on a desktop whose image
// predates act --wait, in place of the settle wait.
var desktopStepPause = time.Duration(api.SandboxDesktopStepPauseMS) * time.Millisecond

// desktopActStepsNote is the act tool description's word on action steps;
// the eval's one-step variant leaves it out.
const desktopActStepsNote = " Several actions you can plan from one screenshot (click a field, type, press tab, type, press enter) go in one call as action steps: they run in order, the screen settling after each, and the call answers with the screen after the last, or stops at the first that fails."

// desktopStepArgs is one of action steps' actions: an act call's action and
// its fields.
type desktopStepArgs struct {
	Action        string   `json:"action" jsonschema:"click, double_click, triple_click, right_click, middle_click, move, drag, mouse_down, mouse_up, scroll, type, key, launch, open, element or choose_file"`
	X             *int     `json:"x,omitempty" jsonschema:"x, as for the call"`
	Y             *int     `json:"y,omitempty" jsonschema:"y, with x"`
	ToX           *int     `json:"to_x,omitempty" jsonschema:"drag's end x"`
	ToY           *int     `json:"to_y,omitempty" jsonschema:"drag's end y"`
	Button        string   `json:"button,omitempty" jsonschema:"mouse_down's and mouse_up's button"`
	Direction     string   `json:"direction,omitempty" jsonschema:"scroll's direction"`
	Amount        int      `json:"amount,omitempty" jsonschema:"scroll's wheel clicks"`
	Text          string   `json:"text,omitempty" jsonschema:"type's text, element's set_text text, or the text a click kind without x and y clicks"`
	Keys          []string `json:"keys,omitempty" jsonschema:"key's keys or chords"`
	App           string   `json:"app,omitempty" jsonschema:"launch's program"`
	Args          []string `json:"args,omitempty" jsonschema:"launch's program arguments"`
	Target        string   `json:"target,omitempty" jsonschema:"open's file path or URL, or choose_file's file path"`
	Ref           int      `json:"ref,omitempty" jsonschema:"element's [ref] from the last tree"`
	ElementAction string   `json:"element_action,omitempty" jsonschema:"element's action"`
}

// act is the step as an act call of a's desktop and scale.
func (st desktopStepArgs) act(a actSandboxDesktopArgs) actSandboxDesktopArgs {
	return actSandboxDesktopArgs{SandboxID: a.SandboxID, Action: st.Action, X: st.X, Y: st.Y, ToX: st.ToX, ToY: st.ToY,
		Button: st.Button, Direction: st.Direction, Amount: st.Amount, Text: st.Text, Keys: st.Keys, App: st.App,
		Args: st.Args, Target: st.Target, Ref: st.Ref, ElementAction: st.ElementAction, Scale: a.Scale}
}

// actBlindSettle takes settle_ms off a call with screenshot false and
// returns it: the wait for the screen after the call's action. It is -1
// when the call takes a screenshot or gives no settle_ms.
func actBlindSettle(a *actSandboxDesktopArgs) (int, error) {
	if a.Screenshot == nil || *a.Screenshot || a.SettleMS == nil {
		return -1, nil
	}
	settle := *a.SettleMS
	if settle < 0 || settle > api.SandboxDesktopSettleMaxMS {
		return -1, invalid("invalid_argument", fmt.Sprintf("settle_ms must be from 0 to %d", api.SandboxDesktopSettleMaxMS))
	}
	a.SettleMS = nil
	return settle, nil
}

// desktopStepsAnswerReserve is the act tool's time a steps call keeps for
// its answer: the steps run until the tool's deadline less this, so a call
// that runs out of time still answers which step it was in and the screen.
const desktopStepsAnswerReserve = desktopActOnceMargin + 10*time.Second

// actSandboxDesktopSteps runs an act call with action steps.
func (m *management) actSandboxDesktopSteps(ctx context.Context, a actSandboxDesktopArgs, blind int) (any, error) {
	steps, err := m.desktopStepsArgv(ctx, a)
	if err != nil {
		return nil, err
	}
	shot, err := actShotOptions(a, m.desktopTreeDefault)
	if err != nil {
		return nil, err
	}
	stepCtx, cancel := desktopStepsContext(ctx)
	defer cancel()
	out := map[string]any{"sandbox_id": a.SandboxID, "action": "steps", "done": true, "steps_done": len(steps)}
	var outputs []map[string]any
	var oldImage bool
	for i, argvs := range steps[:len(steps)-1] {
		output, err := m.desktopRunSettled(stepCtx, a.SandboxID, argvs, api.SandboxDesktopSettleDefaultMS, &oldImage)
		if err != nil {
			return m.actStepFailed(ctx, a.SandboxID, shot, out, i, desktopStepTimedOut(ctx, stepCtx, i, err))
		}
		if output = strings.TrimSpace(output); output != "" {
			outputs = append(outputs, map[string]any{"step": i + 1, "output": output})
			out["step_outputs"] = outputs
		}
	}
	last := len(steps) - 1
	res, err := m.actRun(stepCtx, a.SandboxID, steps[last], shot, blind, out)
	var answered *desktopAnswerError
	switch {
	case errors.As(err, &answered):
		// The last step ran; only the screen or tree after it failed.
		out["screenshot_error"] = answered.err.Error()
		out["next"] = "See the screen with gregale_screenshot_sandbox_desktop."
		return out, nil
	case err != nil:
		return m.actStepFailed(ctx, a.SandboxID, shot, out, last, desktopStepTimedOut(ctx, stepCtx, last, err))
	}
	return res, nil
}

// desktopStepsContext is ctx less desktopStepsAnswerReserve before its
// deadline, the time a steps call's steps have.
func desktopStepsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, deadline.Add(-desktopStepsAnswerReserve))
}

// desktopStepTimedOut is err, or step i running out of the call's time when
// the steps' time is up and the call's is not.
func desktopStepTimedOut(ctx, stepCtx context.Context, i int, err error) error {
	if stepCtx.Err() == nil || ctx.Err() != nil {
		return err
	}
	return invalid("desktop_timeout", fmt.Sprintf("the call ran out of time in step %d, which may have partly run; send the rest in a new call", i+1))
}

// desktopStepsArgv checks an action steps call and returns each step's
// commands; nothing runs when a step is refused.
func (m *management) desktopStepsArgv(ctx context.Context, a actSandboxDesktopArgs) ([][][]string, error) {
	if a.X != nil || a.Y != nil || a.ToX != nil || a.ToY != nil || a.Button != "" || a.Direction != "" || a.Amount != 0 ||
		a.Text != "" || len(a.Keys) > 0 || a.App != "" || len(a.Args) > 0 || a.Target != "" || a.Ref != 0 || a.ElementAction != "" {
		return nil, invalid("invalid_argument", "action steps takes each action's fields in its step, not beside steps")
	}
	if len(a.Steps) == 0 || len(a.Steps) > api.SandboxDesktopActionStepsMax {
		return nil, invalid("invalid_argument", fmt.Sprintf("action steps needs 1 to %d steps; got %d", api.SandboxDesktopActionStepsMax, len(a.Steps)))
	}
	typed, textClicks := 0, 0
	out := make([][][]string, 0, len(a.Steps))
	for i, st := range a.Steps {
		if st.Action == "steps" {
			return nil, invalid("invalid_argument", fmt.Sprintf("step %d: a step cannot be steps", i+1))
		}
		if !slices.Contains(desktopActions, st.Action) {
			return nil, invalid("invalid_argument", fmt.Sprintf("step %d: action must be one of %s", i+1, strings.Join(desktopActions, ", ")))
		}
		sa := st.act(a)
		if err := m.desktopScaleActPoints(ctx, &sa); err != nil {
			return nil, stepError(i, err)
		}
		argvs, err := desktopActionArgv(sa)
		if err != nil {
			return nil, stepError(i, err)
		}
		if argvs[len(argvs)-1][0] != "click-text" {
			typed += utf8.RuneCountInString(st.Text)
		} else if textClicks++; textClicks > api.SandboxDesktopStepsTextClicksMax {
			// Each reads the screen's text (amendment 25).
			return nil, invalid("invalid_argument", fmt.Sprintf("steps click by text at most %d times; click the rest in a later call", api.SandboxDesktopStepsTextClicksMax))
		}
		out = append(out, argvs)
	}
	if typed > api.SandboxDesktopMCPTypeMaxChars {
		return nil, invalid("invalid_argument", fmt.Sprintf("steps type at most %d characters together; got %d", api.SandboxDesktopMCPTypeMaxChars, typed))
	}
	return out, nil
}

// stepError names step i in err when it is a refusal.
func stepError(i int, err error) error {
	var in *inputError
	if errors.As(err, &in) {
		return invalid(in.code, fmt.Sprintf("step %d: %s", i+1, in.message))
	}
	return err
}

// desktopRunSettled runs one action's commands, the last as act --wait so
// the screen settles, settle milliseconds at most, before it returns. Its
// exec gets the action's own time and the settle wait, as desktopActOnce's
// does. A desktop whose image predates --wait refuses it before running
// anything; the command then runs alone, followed by desktopStepPause, and
// *oldImage (when not nil) skips the --wait for the call's later steps.
func (m *management) desktopRunSettled(ctx context.Context, id string, argvs [][]string, settle int, oldImage *bool) (string, error) {
	for _, argv := range argvs[:len(argvs)-1] {
		if _, err := m.desktopRun(ctx, id, argv, desktopTextOutputMax); err != nil {
			return "", err
		}
	}
	last := argvs[len(argvs)-1]
	if oldImage == nil || !*oldImage {
		wait := append([]string{"act", "--settle-ms", strconv.Itoa(settle), "--wait", "--"}, last...)
		timeout := desktopActionTimeout + time.Duration(settle)*time.Millisecond + desktopActOnceMargin
		output, err := m.desktopRunFor(ctx, id, wait, desktopTextOutputMax, timeout)
		if err == nil || !desktopWaitUnknown(err) {
			return output, err
		}
		if oldImage != nil {
			*oldImage = true
		}
	}
	output, err := m.desktopRun(ctx, id, last, desktopTextOutputMax)
	if err != nil {
		return "", err
	}
	return output, sleepContext(ctx, min(desktopStepPause, time.Duration(settle)*time.Millisecond))
}

// desktopWaitRefused is argparse's list of unrecognized arguments, "...: --wait",
// ending an older image's refusal of act --wait.
var desktopWaitRefused = regexp.MustCompile(`:\s+--wait\s*$`)

// desktopWaitUnknown reports whether err is an image older than amendment
// 23 refusing act's --wait, which argparse does before running anything:
// only as the unrecognized arguments argparse lists at the message's end,
// so no other usage error reruns an action.
func desktopWaitUnknown(err error) bool {
	var in *inputError
	return errors.As(err, &in) && in.code == "invalid_argument" && desktopWaitRefused.MatchString(in.message)
}

// actStepFailed answers an action steps call whose step i failed: which
// step, why, and the screen then when the call takes one. A failure that is
// not the step's own (the session is gone, the exec failed) is the call's.
func (m *management) actStepFailed(ctx context.Context, id string, shot *actShot, out map[string]any, i int, err error) (any, error) {
	var in *inputError
	if !errors.As(err, &in) || errors.Is(err, errNotADesktop) {
		return nil, err
	}
	out["done"], out["steps_done"], out["failed_step"], out["error"] = false, i, i+1, in.message
	if shot == nil {
		out["next"] = "See the screen with gregale_screenshot_sandbox_desktop before going on from step " + strconv.Itoa(i+1) + "."
		return out, nil
	}
	raw, shotErr := m.desktopRun(ctx, id, shot.argv, desktopScreenshotMax)
	if shotErr != nil {
		out["screenshot_error"] = shotErr.Error()
		return out, nil //nolint:nilerr // The failed step is the answer; the screen's failure is reported in it.
	}
	return m.actAnswer(ctx, id, shot, out, "", raw)
}
