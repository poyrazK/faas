// adr: 20261124075005 amendment 23 — a desktop_steps action runs its steps in
// order as one action: each but the last as act --wait, the last as the
// action's own command with its screenshot; it stops at the first step that
// fails and answers JSON of how far the steps got, with the screen then.

package vmmdgrpc_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func desktopStep(kind, text string, d *vmmdpb.RunSandboxDesktopAction) *vmmdpb.RunSandboxDesktopStep {
	if d == nil {
		d = &vmmdpb.RunSandboxDesktopAction{}
	}
	return &vmmdpb.RunSandboxDesktopStep{Kind: kind, Text: text, Desktop: d}
}

func stepsAction(settle int32, steps ...*vmmdpb.RunSandboxDesktopStep) *vmmdpb.RunSandboxAction {
	a := desktopAction(api.SandboxDesktopActionSteps, "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: settle, Steps: steps})
	a.TimeoutMs = int64(api.SandboxDesktopStepsTimeoutSec) * 1000
	return a
}

type stepsAnswer struct {
	StepsDone   int    `json:"steps_done"`
	FailedStep  int    `json:"failed_step"`
	Error       string `json:"error"`
	Output      string `json:"output"`
	Truncated   bool   `json:"truncated"`
	StepOutputs []struct {
		Step   int    `json:"step"`
		Output string `json:"output"`
	} `json:"step_outputs"`
}

func stepsEnd(t *testing.T, ev *vmmdpb.RunSandboxEvent) (*vmmdpb.RunSandboxActionDone, stepsAnswer) {
	t.Helper()
	done := ev.GetActionDone()
	var answer stepsAnswer
	if err := json.Unmarshal(done.GetOutput(), &answer); err != nil {
		t.Fatalf("answer %q (error %q): %v", done.GetOutput(), done.GetError(), err)
	}
	return done, answer
}

var (
	shotPath = "/workspace/.gregale-screenshot-" + desktopActionID + ".jpg"
	click    = desktopStep("desktop_click", "", &vmmdpb.RunSandboxDesktopAction{X: 10, Y: 20, HasPoint: true})
	typeHi   = desktopStep("desktop_type", "hi", nil)
	enter    = desktopStep("desktop_key", "", &vmmdpb.RunSandboxDesktopAction{Keys: []string{"Return"}})
)

func TestDesktopStepsRunInOrder(t *testing.T) {
	var ran [][]string
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		ran = append(ran, argv)
		if slices.Contains(argv, "click") {
			return fcvm.SandboxTaskResult{Output: []byte("clicked\n")}, nil
		}
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(200, click, typeHi, enter))
	done, answer := stepsEnd(t, ev)
	if done.GetExitCode() != 0 || answer.StepsDone != 3 || answer.FailedStep != 0 || len(answer.StepOutputs) != 1 ||
		answer.StepOutputs[0].Output != "clicked" {
		t.Fatalf("end %+v, answer %+v", done, answer)
	}
	want := [][]string{
		{"gregale-desktop", "act", "--settle-ms", "500", "--wait", "--", "click", "10", "20", "--button", "left"},
		{"gregale-desktop", "act", "--settle-ms", "500", "--wait", "--", "type", "--", "hi"},
		{"gregale-desktop", "act", "--settle-ms", "200", "--screenshot", shotPath, "--", "key", "--", "Return"},
	}
	if !slices.EqualFunc(ran, want, slices.Equal) {
		t.Fatalf("ran %q", ran)
	}
}

func TestDesktopStepsStopAtTheFirstFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failOn    string
		steps     []*vmmdpb.RunSandboxDesktopStep
		failed    int
		wantError string
	}{
		{"a middle step", "type", []*vmmdpb.RunSandboxDesktopStep{click, typeHi, enter}, 2, "no window"},
		{"the last step", "key", []*vmmdpb.RunSandboxDesktopStep{click, typeHi, enter}, 3, "no window"},
	} {
		var ran [][]string
		ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
			ran = append(ran, argv)
			if slices.Contains(argv, tc.failOn) {
				return fcvm.SandboxTaskResult{ExitCode: 1, Output: []byte("gregale-desktop: no window\n")}, nil
			}
			return fcvm.SandboxTaskResult{}, nil
		}, stepsAction(0, tc.steps...))
		done, answer := stepsEnd(t, ev)
		if done.GetExitCode() != 1 || answer.FailedStep != tc.failed || answer.StepsDone != tc.failed-1 || answer.Error != tc.wantError {
			t.Errorf("%s: end %+v, answer %+v", tc.name, done, answer)
		}
		// The screen after the failure, and nothing after the failed step.
		if got := ran[len(ran)-1]; !slices.Equal(got, []string{"gregale-desktop", "act", "--settle-ms", "0", "--screenshot", shotPath}) {
			t.Errorf("%s: last command %q, want the screenshot", tc.name, got)
		}
		if tc.failed < 3 && slices.ContainsFunc(ran, func(argv []string) bool { return slices.Contains(argv, "Return") }) {
			t.Errorf("%s: a step after the failure ran: %q", tc.name, ran)
		}
	}
}

// An image older than amendment 23 refuses act --wait with a usage error
// before running anything, as it refuses a bare act --wait: the step runs
// alone, and later steps skip it.
func TestDesktopStepsOnAnOlderImage(t *testing.T) {
	var ran [][]string
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		ran = append(ran, argv)
		if slices.Contains(argv, "--wait") {
			return fcvm.SandboxTaskResult{ExitCode: 2}, nil
		}
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(0, click, typeHi, enter))
	done, answer := stepsEnd(t, ev)
	if done.GetExitCode() != 0 || answer.StepsDone != 3 {
		t.Fatalf("end %+v, answer %+v", done, answer)
	}
	want := [][]string{
		{"gregale-desktop", "act", "--settle-ms", "500", "--wait", "--", "click", "10", "20", "--button", "left"},
		{"gregale-desktop", "act", "--settle-ms", "0", "--wait"},
		{"gregale-desktop", "click", "10", "20", "--button", "left"},
		{"gregale-desktop", "type", "--", "hi"},
		{"gregale-desktop", "act", "--settle-ms", "0", "--screenshot", shotPath, "--", "key", "--", "Return"},
	}
	if !slices.EqualFunc(ran, want, slices.Equal) {
		t.Fatalf("ran %q", ran)
	}
}

// A step's own usage error (here a point off the screen) exits 2 as the old
// image's refusal of --wait does; a current image takes a bare act --wait,
// so the step fails instead of running again without the wait.
func TestDesktopStepsUsageErrorOnACurrentImage(t *testing.T) {
	var ran [][]string
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		ran = append(ran, argv)
		if slices.Contains(argv, "click") {
			return fcvm.SandboxTaskResult{ExitCode: 2, Stderr: []byte("gregale-desktop: (10, 20) is outside the 8x8 screen\n")}, nil
		}
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(0, click, typeHi, enter))
	done, answer := stepsEnd(t, ev)
	if done.GetExitCode() != 1 || answer.FailedStep != 1 || answer.StepsDone != 0 || answer.Error != "(10, 20) is outside the 8x8 screen" {
		t.Fatalf("end %+v, answer %+v", done, answer)
	}
	if slices.ContainsFunc(ran, func(argv []string) bool { return argv[1] == "click" || slices.Contains(argv, "hi") }) {
		t.Fatalf("the step ran again, or a later one ran: %q", ran)
	}
}

// The answer keeps each output and the error to
// SandboxDesktopStepOutputMaxBytes and itself to the action's
// max_output_bytes, and says when it cut one.
func TestDesktopStepsTruncate(t *testing.T) {
	long := strings.Repeat("é", api.SandboxDesktopStepOutputMaxBytes)
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		return fcvm.SandboxTaskResult{Output: []byte(long)}, nil
	}, stepsAction(0, click, click, click, enter))
	done, answer := stepsEnd(t, ev)
	if done.GetExitCode() != 0 || answer.StepsDone != 4 || !answer.Truncated || len(done.GetOutput()) > 4096 ||
		len(answer.Output) > api.SandboxDesktopStepOutputMaxBytes || !utf8.ValidString(answer.Output) || len(answer.StepOutputs) == 3 {
		t.Fatalf("end %d bytes, answer done %d truncated %v, output %d bytes, %d step outputs",
			len(done.GetOutput()), answer.StepsDone, answer.Truncated, len(answer.Output), len(answer.StepOutputs))
	}
	// A guest output cut at max_output_bytes is marked too.
	ev = vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		return fcvm.SandboxTaskResult{Output: []byte("x"), Truncated: true}, nil
	}, stepsAction(0, enter))
	if _, answer := stepsEnd(t, ev); !answer.Truncated || answer.Output != "x" {
		t.Fatalf("a cut guest output: %+v", answer)
	}
	// An error is cut as an output is.
	ev = vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		if slices.Contains(argv, "Return") {
			return fcvm.SandboxTaskResult{ExitCode: 1, Output: []byte(strings.Repeat("e", 3*api.SandboxDesktopStepOutputMaxBytes))}, nil
		}
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(0, enter))
	if _, answer := stepsEnd(t, ev); !answer.Truncated || len(answer.Error) != api.SandboxDesktopStepOutputMaxBytes {
		t.Fatalf("a long error: truncated %v, %d bytes", answer.Truncated, len(answer.Error))
	}
}

// A mouse press at a point moves there first, as one action does; the
// last step's move runs before the action's own command.
func TestDesktopStepsMoveBeforeAPress(t *testing.T) {
	down := desktopStep("desktop_mouse_down", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 2, HasPoint: true})
	up := desktopStep("desktop_mouse_up", "", &vmmdpb.RunSandboxDesktopAction{X: 3, Y: 4, HasPoint: true})
	var ran [][]string
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		ran = append(ran, argv)
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(0, down, up))
	if done, answer := stepsEnd(t, ev); done.GetExitCode() != 0 || answer.StepsDone != 2 {
		t.Fatalf("end %+v, answer %+v", done, answer)
	}
	want := [][]string{
		{"gregale-desktop", "move", "1", "2"},
		{"gregale-desktop", "act", "--settle-ms", "500", "--wait", "--", "down", "--button", "left"},
		{"gregale-desktop", "move", "3", "4"},
		{"gregale-desktop", "act", "--settle-ms", "0", "--screenshot", shotPath, "--", "up", "--button", "left"},
	}
	if !slices.EqualFunc(ran, want, slices.Equal) {
		t.Fatalf("ran %q", ran)
	}
}

func TestDesktopStepsRefusals(t *testing.T) {
	eleven := make([]*vmmdpb.RunSandboxDesktopStep, api.SandboxDesktopActionStepsMax+1)
	for i := range eleven {
		eleven[i] = click
	}
	nested := desktopStep("desktop_click", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 1, HasPoint: true, Steps: []*vmmdpb.RunSandboxDesktopStep{click}})
	tooLong := strings.Repeat("a", api.SandboxDesktopActionTypeMaxChars)
	slow := stepsAction(0, click)
	slow.TimeoutMs = int64(api.SandboxDesktopStepsTimeoutSec+1) * 1000
	for name, a := range map[string]*vmmdpb.RunSandboxAction{
		"no steps":        stepsAction(0),
		"eleven":          stepsAction(0, eleven...),
		"a screenshot":    stepsAction(0, desktopStep("desktop_screenshot", "", nil)),
		"steps in a step": stepsAction(0, desktopStep(api.SandboxDesktopActionSteps, "", nil)),
		"nested":          stepsAction(0, nested),
		"no fields":       stepsAction(0, &vmmdpb.RunSandboxDesktopStep{Kind: "desktop_click"}),
		"a bad step":      stepsAction(0, click, desktopStep("desktop_click", "", &vmmdpb.RunSandboxDesktopAction{X: 1920, Y: 1, HasPoint: true})),
		"typed too much":  stepsAction(0, desktopStep("desktop_type", tooLong, nil), desktopStep("desktop_type", "b", nil)),
		"over its time":   slow,
	} {
		if _, problem := vmmdgrpc.SessionActionCommand(a, desktopWake()); problem == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	// The steps' time is theirs alone: one action keeps the plan's.
	if _, problem := vmmdgrpc.SessionActionCommand(stepsAction(0, click), desktopWake()); problem != "" {
		t.Fatalf("steps within their time: %s", problem)
	}
	one := desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 1, HasPoint: true})
	one.TimeoutMs = int64(api.SandboxDesktopStepsTimeoutSec) * 1000
	if _, problem := vmmdgrpc.SessionActionCommand(one, desktopWake()); problem == "" {
		t.Fatal("a click took the steps' time")
	}
}

// A step that uses the action's whole time ends the steps there.
func TestDesktopStepsShareTheTimeout(t *testing.T) {
	a := stepsAction(0, click, typeHi)
	a.TimeoutMs = 30
	ev := vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, timeout time.Duration) (fcvm.SandboxTaskResult, error) {
		if slices.Contains(argv, "--screenshot") && len(argv) == 6 {
			return fcvm.SandboxTaskResult{}, nil
		}
		time.Sleep(timeout)
		return fcvm.SandboxTaskResult{TimedOut: true}, nil
	}, a)
	done, answer := stepsEnd(t, ev)
	if done.GetExitCode() != 1 || answer.FailedStep != 1 || !strings.Contains(answer.Error, "time") {
		t.Fatalf("end %+v, answer %+v", done, answer)
	}
}

func waitStep(ms int32) *vmmdpb.RunSandboxDesktopStep {
	return desktopStep(api.SandboxDesktopStepWait, "", &vmmdpb.RunSandboxDesktopAction{SettleMs: ms})
}

// adr: 20261215080439 amendment 5 — a wait step runs no command and pauses
// before the next step; as the last step it pauses before the screenshot.
func TestDesktopStepsWait(t *testing.T) {
	type call struct {
		argv []string
		at   time.Time
	}
	run := func(a *vmmdpb.RunSandboxAction) (*vmmdpb.RunSandboxActionDone, stepsAnswer, []call) {
		var ran []call
		done, answer := stepsEnd(t, vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
			ran = append(ran, call{argv, time.Now()})
			return fcvm.SandboxTaskResult{}, nil
		}, a))
		return done, answer, ran
	}
	shot := []string{"gregale-desktop", "act", "--settle-ms", "0", "--screenshot", shotPath}
	for _, tc := range []struct {
		name  string
		steps []*vmmdpb.RunSandboxDesktopStep
		last  []string
	}{
		{"between steps", []*vmmdpb.RunSandboxDesktopStep{click, waitStep(60), enter}, append(slices.Clone(shot), "--", "key", "--", "Return")},
		{"last", []*vmmdpb.RunSandboxDesktopStep{click, waitStep(60)}, shot},
	} {
		done, answer, ran := run(stepsAction(0, tc.steps...))
		if done.GetExitCode() != 0 || answer.StepsDone != len(tc.steps) || len(ran) != 2 || !slices.Equal(ran[1].argv, tc.last) {
			t.Errorf("%s: end %+v, answer %+v, ran %v", tc.name, done, answer, ran)
			continue
		}
		if gap := ran[1].at.Sub(ran[0].at); gap < 60*time.Millisecond {
			t.Errorf("%s: only %s between the commands", tc.name, gap)
		}
	}
	// A wait past the action's time fails at once, with the screen then.
	short := stepsAction(0, click, waitStep(5_000), enter)
	short.TimeoutMs = 1_000
	began := time.Now()
	done, answer, ran := run(short)
	if done.GetExitCode() != 1 || answer.StepsDone != 1 || answer.FailedStep != 2 || !slices.Equal(ran[len(ran)-1].argv, shot) ||
		time.Since(began) > time.Second {
		t.Errorf("past the time: end %+v, answer %+v, ran %v", done, answer, ran)
	}
	over := vmmdgrpc.RunDesktopSteps(t.Context(), func([]string, time.Duration) (fcvm.SandboxTaskResult, error) {
		t.Error("a refused action ran a command")
		return fcvm.SandboxTaskResult{}, nil
	}, stepsAction(0, click, waitStep(int32(api.SandboxDesktopStepsWaitMaxMS)), waitStep(1), enter))
	if !strings.Contains(over.GetActionDone().GetError(), "wait at most") {
		t.Errorf("waits past the cap: %+v", over.GetActionDone())
	}
}

// adr: 20261215080439 amendment 11 — a wait step that ends once the screen
// is quiet asks the guest; a guest that cannot answer costs the whole wait,
// never the action, and a short wait is slept through.
func TestDesktopStepsWaitUntilQuiet(t *testing.T) {
	quiet := func(ms int32) *vmmdpb.RunSandboxDesktopStep {
		st := waitStep(ms)
		st.Desktop.UntilQuiet = true
		return st
	}
	for _, tc := range []struct {
		name  string
		step  *vmmdpb.RunSandboxDesktopStep
		guest fcvm.SandboxTaskResult
		err   error
		asks  bool
		full  bool
	}{
		{"the guest ends it", quiet(1_200), fcvm.SandboxTaskResult{}, nil, true, false},
		{"an older image", quiet(1_200), fcvm.SandboxTaskResult{ExitCode: 2, Stderr: []byte("invalid choice")}, nil, true, true},
		{"the guest runs out of time", quiet(1_200), fcvm.SandboxTaskResult{TimedOut: true}, nil, true, true},
		{"the guest cannot be reached", quiet(1_200), fcvm.SandboxTaskResult{}, errors.New("no guest"), true, true},
		{"a short wait", quiet(1_000), fcvm.SandboxTaskResult{}, nil, false, true},
		{"a fixed wait", waitStep(1_200), fcvm.SandboxTaskResult{}, nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			asked := 0
			began := time.Now()
			done, answer := stepsEnd(t, vmmdgrpc.RunDesktopSteps(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
				if argv[1] != "wait-quiet" {
					return fcvm.SandboxTaskResult{}, nil
				}
				asked++
				if !slices.Equal(argv, []string{"gregale-desktop", "wait-quiet", "--max-ms", "1200"}) {
					t.Errorf("asked %v", argv)
				}
				return tc.guest, tc.err
			}, stepsAction(0, click, tc.step)))
			took := time.Since(began)
			if done.GetExitCode() != 0 || answer.StepsDone != 2 || (asked == 1) != tc.asks {
				t.Errorf("end %+v, answer %+v, asked %d", done, answer, asked)
			}
			if ms := time.Duration(tc.step.Desktop.SettleMs) * time.Millisecond; tc.full != (took >= ms) {
				t.Errorf("took %s of %s", took, ms)
			}
		})
	}
}
