package agentd_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func use(id, name, input string) desktoprun.ToolUse {
	u := desktoprun.ToolUse{ID: id, Name: name, Toolset: desktoprun.ToolsetName}
	if input != "" {
		u.Input = json.RawMessage(input)
	}
	return u
}

// adr: 20261215080439 amendment 1 §1–2 — a turn's consecutive
// screen-changing members run as one action: desktop_steps for several, a
// screenshot right after them folded in, and the screen kept when the turn
// ends with an action; anything else runs alone as before.
func TestDesktopRunGroupPlan(t *testing.T) {
	click := use("c", "left_click", `{"coordinate":[10,10]}`)
	typ := use("t", "type", `{"text":"hello"}`)
	key := use("k", "key", `{"text":"Return"}`)
	shot := use("s", "screenshot", "")
	zoom := use("z", "zoom", `{"region":[0,0,100,100]}`)
	wait := use("w", "wait", `{"duration":1}`)
	off := use("o", "left_click", `{"coordinate":[5000,10]}`)
	help := desktoprun.ToolUse{ID: "h", Name: desktoprun.ToolRequestHelp}
	for _, tc := range []struct {
		name                         string
		uses                         []desktoprun.ToolUse
		i                            int
		answered                     map[string]bool
		ok                           bool
		kind                         string
		start, end, shot             int
		screenAfter, keepsScreenshot bool
		steps                        int
	}{
		{name: "chain then screenshot", uses: []desktoprun.ToolUse{click, typ, key, shot}, ok: true, kind: api.SandboxDesktopActionSteps,
			end: 3, shot: 3, keepsScreenshot: true, steps: 3},
		{name: "chain ends the turn", uses: []desktoprun.ToolUse{click, typ}, ok: true, kind: api.SandboxDesktopActionSteps,
			end: 2, shot: -1, screenAfter: true, keepsScreenshot: true, steps: 2},
		{name: "chain then wait", uses: []desktoprun.ToolUse{click, typ, wait}, ok: true, kind: api.SandboxDesktopActionSteps,
			end: 2, shot: -1, steps: 2},
		{name: "one action then zoom", uses: []desktoprun.ToolUse{click, zoom}, ok: true, kind: "desktop_click", end: 1, shot: 1,
			keepsScreenshot: true},
		{name: "one action ends the turn", uses: []desktoprun.ToolUse{shot, click}, i: 1, ok: true, kind: "desktop_click", start: 1,
			end: 2, shot: -1, screenAfter: true, keepsScreenshot: true},
		{name: "one action then wait runs alone", uses: []desktoprun.ToolUse{click, wait}},
		{name: "screenshot runs alone", uses: []desktoprun.ToolUse{shot, click}},
		{name: "help runs alone", uses: []desktoprun.ToolUse{help, click}},
		{name: "refused member ends the chain", uses: []desktoprun.ToolUse{click, typ, off, key}, ok: true,
			kind: api.SandboxDesktopActionSteps, end: 2, shot: -1, steps: 2},
		{name: "refused member alone", uses: []desktoprun.ToolUse{off, key}},
		{name: "answered block ends the chain", uses: []desktoprun.ToolUse{click, typ, key}, answered: map[string]bool{"k": true}, ok: true,
			kind: api.SandboxDesktopActionSteps, end: 2, shot: -1, steps: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, args, start, end, shotAt, screenAfter, ok := agentd.DesktopRunGroupPlan(tc.uses, tc.i, tc.answered, 1280, 800, false)
			if ok != tc.ok {
				t.Fatalf("ok = %t, want %t", ok, tc.ok)
			}
			if !ok {
				return
			}
			if kind != tc.kind || start != tc.start || end != tc.end || shotAt != tc.shot || screenAfter != tc.screenAfter ||
				args.Screenshot != tc.keepsScreenshot || len(args.Steps) != tc.steps {
				t.Errorf("got kind %s blocks [%d,%d) shot %d screenAfter %t screenshot %t steps %d", kind, start, end, shotAt,
					screenAfter, args.Screenshot, len(args.Steps))
			}
			if refusal := agentstore.ValidateDesktopAction(kind, args); refusal != "" {
				t.Errorf("the group's action does not validate: %s", refusal)
			}
		})
	}
}

// A chain is cut at SandboxDesktopActionStepsMax steps and at the typed
// characters one action may carry.
func TestDesktopRunGroupPlanLimits(t *testing.T) {
	var uses []desktoprun.ToolUse
	for i := range api.SandboxDesktopActionStepsMax + 3 {
		uses = append(uses, use(string(rune('a'+i)), "key", `{"text":"Tab"}`))
	}
	_, args, _, end, _, _, ok := agentd.DesktopRunGroupPlan(uses, 0, nil, 1280, 800, false)
	if !ok || len(args.Steps) != api.SandboxDesktopActionStepsMax || end != api.SandboxDesktopActionStepsMax {
		t.Fatalf("steps cap: ok %t, %d steps, end %d", ok, len(args.Steps), end)
	}
	long := strings.Repeat("x", api.SandboxDesktopActionTypeMaxChars/2+1)
	text, _ := json.Marshal(map[string]string{"text": long})
	typing := []desktoprun.ToolUse{use("1", "type", string(text)), use("2", "type", string(text)), use("3", "key", `{"text":"Return"}`)}
	_, args, _, end, _, _, ok = agentd.DesktopRunGroupPlan(typing, 0, nil, 1280, 800, false)
	if ok || end != 1 {
		t.Fatalf("typed cap: ok %t end %d, want the first type alone", ok, end)
	}
	_, args, start, end, _, _, ok := agentd.DesktopRunGroupPlan(typing, 1, nil, 1280, 800, false)
	if !ok || start != 1 || end != 3 || len(args.Steps) != 2 {
		t.Fatalf("after the cut: ok %t [%d,%d) %d steps", ok, start, end, len(args.Steps))
	}
}

// adr: 20261215080439 amendment 1 §1 — the steps done answer OK, the failed
// one its error and the rest are not run; an answer that is not the steps'
// fails the first.
func TestDesktopRunGroupProgress(t *testing.T) {
	code := func(c int) *int { return &c }
	for _, tc := range []struct {
		name         string
		n            int
		res          agentstore.SandboxActionResult
		done, failed int
		why          string
	}{
		{"all done", 3, agentstore.SandboxActionResult{ExitCode: code(0), Output: []byte(`{"steps_done":3}`)}, 3, -1, ""},
		{"step 2 failed", 3, agentstore.SandboxActionResult{ExitCode: code(1),
			Output: []byte(`{"steps_done":1,"failed_step":2,"error":"no window there"}`)}, 1, 1, "no window there"},
		{"not the steps' answer", 3, agentstore.SandboxActionResult{ExitCode: code(-1), Output: []byte("the action did not end in time")},
			0, 0, "the action did not end in time"},
		{"failed without a failed step", 3, agentstore.SandboxActionResult{ExitCode: code(1), Output: []byte(`{"steps_done":1}`)},
			1, 1, "the action failed"},
		{"exit 0 with a cut answer", 3, agentstore.SandboxActionResult{ExitCode: code(0), Output: []byte(`{"steps_do`)}, 3, -1, ""},
		{"one step done", 1, agentstore.SandboxActionResult{ExitCode: code(0)}, 1, -1, ""},
		{"one step failed", 1, agentstore.SandboxActionResult{ExitCode: code(2), Output: []byte("off the screen")}, 0, 0, "off the screen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done, failed, why := agentd.DesktopRunGroupProgress(tc.n, tc.res)
			if done != tc.done || failed != tc.failed || why != tc.why {
				t.Errorf("got %d done, failed %d (%q); want %d, %d (%q)", done, failed, why, tc.done, tc.failed, tc.why)
			}
		})
	}
}

// adr: 20261215080439 amendment 5 — with waits on, a wait after the first
// action is a step of the group; one that nothing of the group follows, or
// that comes first, still runs alone.
func TestDesktopRunGroupPlanWaits(t *testing.T) {
	click := use("c", "left_click", `{"coordinate":[10,10]}`)
	typ := use("t", "type", `{"text":"hello"}`)
	shot := use("s", "screenshot", "")
	wait := use("w", "wait", `{"duration":1.5}`)
	long := use("l", "wait", `{"duration":600}`)
	help := desktoprun.ToolUse{ID: "h", Name: desktoprun.ToolRequestHelp}
	for _, tc := range []struct {
		name        string
		uses        []desktoprun.ToolUse
		ok          bool
		end, shot   int
		screenAfter bool
		waits       []int // each step's wait_ms, -1 for an action
	}{
		{"waits between actions", []desktoprun.ToolUse{click, wait, typ, wait, shot}, true, 4, 4, false, []int{-1, 1500, -1, 1500}},
		{"one action, a wait and a screenshot", []desktoprun.ToolUse{click, wait, shot}, true, 2, 2, false, []int{-1, 1500}},
		{"a wait ends the turn", []desktoprun.ToolUse{click, wait}, true, 2, -1, true, []int{-1, 1500}},
		{"a wait is clamped", []desktoprun.ToolUse{click, long, typ}, true, 3, -1, true, []int{-1, api.SandboxDesktopStepsWaitMaxMS, -1}},
		{"waits past the cap cut the chain", []desktoprun.ToolUse{click, typ, long, wait, typ}, true, 2, -1, false, []int{-1, -1}},
		{"a wait before help is left alone", []desktoprun.ToolUse{click, typ, wait, wait, help}, true, 2, -1, false, []int{-1, -1}},
		{"one action, a wait, then help", []desktoprun.ToolUse{click, wait, help}, false, 0, 0, false, nil},
		{"a leading wait runs alone", []desktoprun.ToolUse{wait, click}, false, 0, 0, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, args, _, end, shotAt, screenAfter, ok := agentd.DesktopRunGroupPlan(tc.uses, 0, nil, 1280, 800, true)
			if ok != tc.ok {
				t.Fatalf("ok = %t, want %t", ok, tc.ok)
			}
			if !ok {
				return
			}
			var got []int
			for _, st := range args.Steps {
				if st.Kind == api.SandboxDesktopStepWait {
					got = append(got, st.WaitMS)
				} else {
					got = append(got, -1)
				}
			}
			if end != tc.end || shotAt != tc.shot || screenAfter != tc.screenAfter || !slices.Equal(got, tc.waits) {
				t.Errorf("got end %d shot %d screenAfter %t steps %v", end, shotAt, screenAfter, got)
			}
			if refusal := agentstore.ValidateDesktopAction(kind, args); refusal != "" {
				t.Errorf("the group's action does not validate: %s", refusal)
			}
		})
	}
}

// adr: 20261215080439 amendment 11 — only the wait right before the
// screenshot ends once the screen is quiet.
func TestDesktopRunGroupQuietWaits(t *testing.T) {
	click := use("c", "left_click", `{"coordinate":[10,10]}`)
	typ := use("t", "type", `{"text":"hello"}`)
	shot := use("s", "screenshot", "")
	wait := use("w", "wait", `{"duration":3}`)
	for _, tc := range []struct {
		name  string
		uses  []desktoprun.ToolUse
		quiet []bool
	}{
		{"before a screenshot", []desktoprun.ToolUse{click, wait, shot}, []bool{false, true}},
		{"at the end of the turn", []desktoprun.ToolUse{click, wait}, []bool{false, true}},
		{"only the last of several", []desktoprun.ToolUse{click, wait, typ, wait, shot}, []bool{false, false, false, true}},
		{"between steps", []desktoprun.ToolUse{click, wait, typ, shot}, []bool{false, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []bool
			for _, st := range agentd.DesktopRunGroupQuiet(tc.uses, 1280, 800) {
				got = append(got, st.UntilQuiet)
				if st.UntilQuiet && st.WaitMS != 3000 {
					t.Errorf("the wait lost its time: %+v", st)
				}
			}
			if !slices.Equal(got, tc.quiet) {
				t.Errorf("until quiet = %v, want %v", got, tc.quiet)
			}
		})
	}
}
