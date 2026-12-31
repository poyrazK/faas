package agentd

// ADR-20261215080439 amendment 1: a run turn's consecutive screen-changing
// toolset members run as one desktop_steps action, a screenshot or zoom
// right after them is folded in, and a turn that ends with an action gets
// the screen after it. Each block still gets its own tool_result. With
// amendment 5's switch a wait between them is a step too, and with
// amendment 11's the wait right before the screen is kept ends once the
// screen is quiet.

import (
	"context"
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/desktopscale"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// desktopRunStepMembers are the toolset members that change the screen and
// run as desktop_steps steps.
var desktopRunStepMembers = map[string]bool{
	"left_click": true, "right_click": true, "middle_click": true, "double_click": true, "triple_click": true,
	"left_click_drag": true, "mouse_move": true, "left_mouse_down": true, "left_mouse_up": true,
	"scroll": true, "type": true, "key": true,
}

// desktopRunGroup is one action standing for several blocks of a turn:
// uses[start:end] are its steps, and shot, when not -1, the screenshot or
// zoom block folded in after them.
type desktopRunGroup struct {
	start, end int
	steps      []agentstore.SandboxDesktopStep
	shot       int
	crop       *desktopscale.Region
	// screenAfter is set when the turn ends with the group's last step:
	// that block answers with the screen after it.
	screenAfter bool
}

// planDesktopRunGroup is the group that starts at uses[i], if any: at least
// one step member that maps and validates, and either more steps, a folded
// screenshot, or the end of the turn. ok is false when uses[i] runs alone
// as before. With waits, a wait after the first step is a step as well
// (amendment 5), unless nothing of the group follows it.
func planDesktopRunGroup(uses []desktoprun.ToolUse, i int, answered map[string]bool, w, h int, waits bool) (desktopRunGroup, bool) {
	g := desktopRunGroup{start: i, end: i, shot: -1}
	typed, waited := 0, 0
	for j := i; j < len(uses) && len(g.steps) < api.SandboxDesktopActionStepsMax; j++ {
		u := uses[j]
		if waits && len(g.steps) > 0 && !answered[u.ID] && u.Toolset == desktoprun.ToolsetName && u.Name == "wait" {
			ms := int(desktopRunWaitFor(u.Input).Milliseconds())
			if waited+ms > api.SandboxDesktopStepsWaitMaxMS {
				break
			}
			waited += ms
			g.steps = append(g.steps, agentstore.SandboxDesktopStep{Kind: api.SandboxDesktopStepWait, WaitMS: ms})
			g.end = j + 1
			continue
		}
		if answered[u.ID] || u.Toolset != desktoprun.ToolsetName || !desktopRunStepMembers[u.Name] {
			break
		}
		kind, args, _, refusal := desktopRunAction(u.Name, u.Input, w, h)
		if refusal != "" || agentstore.ValidateDesktopAction(kind, args) != "" {
			// It answers its refusal on its own, after the steps before it.
			break
		}
		if n := utf8.RuneCountInString(args.Text); kind != "desktop_click" && typed+n > api.SandboxDesktopActionTypeMaxChars {
			break
		}
		if kind != "desktop_click" {
			typed += utf8.RuneCountInString(args.Text)
		}
		g.steps = append(g.steps, desktopRunStep(kind, args))
		g.end = j + 1
	}
	if len(g.steps) == 0 {
		return g, false
	}
	if g.end < len(uses) {
		u := uses[g.end]
		if !answered[u.ID] && u.Toolset == desktoprun.ToolsetName && (u.Name == "screenshot" || u.Name == "zoom") {
			if _, _, crop, refusal := desktopRunAction(u.Name, u.Input, w, h); refusal == "" {
				g.shot, g.crop = g.end, crop
			}
		}
		for g.shot < 0 && g.steps[len(g.steps)-1].Kind == api.SandboxDesktopStepWait {
			// Nothing of the group follows the wait: it runs on its own.
			g.steps, g.end = g.steps[:len(g.steps)-1], g.end-1
		}
	} else {
		g.screenAfter = true
	}
	return g, len(g.steps) > 1 || g.shot >= 0 || g.screenAfter
}

// untilQuiet has a wait that is the group's last step, right before its
// screenshot, end once the screen is quiet (amendment 11). A wait between
// two steps keeps its whole time: the step after it would act on a screen
// the model has not seen.
func (g *desktopRunGroup) untilQuiet() {
	if last := len(g.steps) - 1; g.steps[last].Kind == api.SandboxDesktopStepWait {
		g.steps[last].UntilQuiet = true
	}
}

func desktopRunStep(kind string, a agentstore.SandboxActionArgs) agentstore.SandboxDesktopStep {
	return agentstore.SandboxDesktopStep{Kind: kind, X: a.X, Y: a.Y, ToX: a.ToX, ToY: a.ToY, Button: a.Button, Double: a.Double,
		Triple: a.Triple, Direction: a.Direction, Amount: a.Amount, Text: a.Text, Keys: a.Keys}
}

// action is the group's one desktop action: its only step's kind and
// fields, or desktop_steps; it keeps a screenshot when a block wants one.
func (g desktopRunGroup) action() (string, agentstore.SandboxActionArgs) {
	shot := g.shot >= 0 || g.screenAfter
	if len(g.steps) == 1 {
		args := g.steps[0].Args()
		args.Screenshot = shot
		return g.steps[0].Kind, args
	}
	return api.SandboxDesktopActionSteps, agentstore.SandboxActionArgs{Steps: g.steps, Screenshot: shot}
}

// desktopRunStepsAnswer is how far a desktop_steps action got (vmmd's
// answer, amendment 23 item 10).
type desktopRunStepsAnswer struct {
	StepsDone  *int   `json:"steps_done"`
	FailedStep int    `json:"failed_step"`
	Error      string `json:"error"`
}

// groupProgress is how many of the group's steps ran and, when one failed,
// its index from 0 and why.
func (g desktopRunGroup) progress(res agentstore.SandboxActionResult) (done, failed int, why string) {
	ok := res.ExitCode != nil && *res.ExitCode == 0
	if len(g.steps) == 1 {
		if ok {
			return 1, -1, ""
		}
		return 0, 0, desktopRunActionError(res)
	}
	// The exit code decides; the answer says where a failure stopped.
	if ok {
		return len(g.steps), -1, ""
	}
	var a desktopRunStepsAnswer
	if res.ExitCode == nil || json.Unmarshal(res.Output, &a) != nil || a.StepsDone == nil {
		// Not the steps' answer (the action timed out, or a vmmd that
		// refuses the kind): the first step carries the error.
		return 0, 0, desktopRunActionError(res)
	}
	at := a.FailedStep - 1
	if a.FailedStep < 1 || a.FailedStep > len(g.steps) {
		at = min(max(*a.StepsDone, 0), len(g.steps)-1)
	}
	why = a.Error
	if why == "" {
		why = "the action failed"
	}
	return at, at, why
}

// runDesktopRunGroup runs the group as one action and answers every block
// it stands for, in order. A nil answer means the run ended underneath.
func (s *Sandboxes) runDesktopRunGroup(ctx context.Context, work *desktopRunWork, uses []desktoprun.ToolUse, g desktopRunGroup) []agentstore.SandboxDesktopRunResult {
	// Its own key space: a replica without grouping records block start
	// alone under run:<id>:<step>:<start>, another kind under the same key.
	key := "run:" + work.run.ID + ":" + strconv.Itoa(work.run.Steps) + ":g" + strconv.Itoa(g.start)
	kind, args := g.action()
	res, seq, problem := s.desktopRunActionResult(ctx, work, key, kind, args)
	if problem != "" {
		return nil
	}
	done, failed, why := g.progress(res)
	out := make([]agentstore.SandboxDesktopRunResult, 0, g.end-g.start+1)
	for k := range g.end - g.start {
		u := uses[g.start+k]
		switch {
		case k < done:
			out = append(out, agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input,
				Seq: seq, Text: "OK"})
		case k == failed:
			r := desktopRunError(u, why)
			r.Seq = seq
			out = append(out, r)
		default:
			out = append(out, desktopRunNotExecuted(u))
		}
	}
	if g.shot >= 0 {
		u := uses[g.shot]
		if failed >= 0 {
			if u.Always {
				// An OpenAI call's screenshot runs on its own after the
				// failure (amendment 3): the run loop takes it next.
				return out
			}
			out = append(out, desktopRunNotExecuted(u))
			return out
		}
		r := agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, Seq: seq}
		s.desktopRunGroupShot(ctx, res, seq, g.crop, &r, true)
		return append(out, r)
	}
	if g.screenAfter && failed < 0 {
		// The screen after the turn rides on its last block; without it the
		// block still answers OK.
		s.desktopRunGroupShot(ctx, res, seq, nil, &out[len(out)-1], false)
	}
	return out
}

// desktopRunGroupShot puts the action's kept screenshot on r. When must is
// set (a screenshot block), a missing one is the block's error.
func (s *Sandboxes) desktopRunGroupShot(ctx context.Context, res agentstore.SandboxActionResult, seq int, crop *desktopscale.Region,
	r *agentstore.SandboxDesktopRunResult, must bool) {
	if res.Screenshot.Key == "" {
		if must {
			r.IsError, r.Text = true, "the screenshot was not kept: the screen could not be captured"
		}
		return
	}
	img, err := s.desktopRunScreenshot(ctx, res.Screenshot, crop)
	if err != nil {
		if must {
			r.IsError, r.Text = true, "the screenshot could not be read: "+err.Error()
		}
		return
	}
	r.Image, r.ShotSeq = img, seq
}
