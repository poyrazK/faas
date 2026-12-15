package mcpmanagement

// adr: 20261124075005 amendment 23 — one act call runs several actions in
// order: each step but the last as act --wait, the last as one action does;
// it stops at the first step that fails and answers which, why and the
// screen then. Nothing runs when a step is refused.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// resultText is a tool result's first text.
func resultText(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	if text, ok := res.Content[0].(*mcp.TextContent); ok {
		return text.Text
	}
	return ""
}

// execsBut is the guest commands f ran, without the screen-size reads.
func execsBut(f *sandboxAPI) [][]any {
	var out [][]any
	for _, argv := range execArgvs(f) {
		if argv[0] != "size" {
			out = append(out, argv)
		}
	}
	return out
}

func TestActStepsRunInOrderAndAnswerTheLastScreen(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps", "settle_ms": 0,
		"steps": []any{
			map[string]any{"action": "click", "x": 10, "y": 20},
			map[string]any{"action": "type", "text": "--ada"},
			map[string]any{"action": "scroll", "direction": "down", "x": 5, "y": 6},
			map[string]any{"action": "key", "keys": []string{"Return"}},
		}})
	if res.IsError || resultImage(res) == nil || stringField(t, out, "action") != "steps" || string(out["steps_done"]) != "4" || string(out["done"]) != "true" {
		t.Fatalf("steps = %v", out)
	}
	want := [][]any{
		{"act", "--settle-ms", "500", "--wait", "--", "click", "10", "20"},
		{"act", "--settle-ms", "500", "--wait", "--", "type", "--", "--ada"},
		{"move", "5", "6"},
		{"act", "--settle-ms", "500", "--wait", "--", "scroll", "down", "3"},
		{"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "key", "--", "Return"},
	}
	if got := execsBut(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
}

func TestActStepsStopAtTheFirstFailure(t *testing.T) {
	f := desktopFake(t)
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); slices.Contains(argv, any("--wait")) && slices.Contains(argv, any("click")) {
			return http.StatusOK, map[string]any{"stdout": "clicked\n", "exit_code": 0}
		}
		return answer(body)
	}
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps",
		"steps": []any{
			map[string]any{"action": "click", "x": 10, "y": 20},
			map[string]any{"action": "element", "ref": 9, "element_action": "press"},
			map[string]any{"action": "type", "text": "never"},
		}})
	if res.IsError || resultImage(res) == nil || string(out["done"]) != "false" || string(out["failed_step"]) != "2" ||
		string(out["steps_done"]) != "1" || !strings.Contains(stringField(t, out, "error"), "take a new tree") {
		t.Fatalf("failed steps = %v", out)
	}
	// The steps that ran keep their output.
	if !strings.Contains(string(out["step_outputs"]), "clicked") {
		t.Fatalf("step outputs lost: %v", out)
	}
	got := execsBut(f)
	if len(got) != 3 || got[1][5] != "element" || got[2][0] != "screenshot" {
		t.Fatalf("argvs = %v", got)
	}
	for _, argv := range got {
		if slices.Contains(argv, any("never")) {
			t.Fatalf("a step after the failure ran: %v", got)
		}
	}

	// Without a screenshot, the failure says where to look.
	f.execs = nil
	_, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps", "screenshot": false,
		"steps": []any{map[string]any{"action": "element", "ref": 9, "element_action": "press"}}})
	if string(out["failed_step"]) != "1" || !strings.Contains(stringField(t, out, "next"), "step 1") {
		t.Fatalf("blind failed steps = %v", out)
	}
}

func TestActStepsRefusalsRunNothing(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	click := map[string]any{"action": "click", "x": 1, "y": 2}
	eleven := make([]any, 11)
	for i := range eleven {
		eleven[i] = click
	}
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no steps":        {map[string]any{"action": "steps"}, "1 to 10 steps"},
		"eleven":          {map[string]any{"action": "steps", "steps": eleven}, "1 to 10 steps"},
		"fields beside":   {map[string]any{"action": "steps", "x": 1, "y": 2, "steps": []any{click}}, "in its step"},
		"steps in a step": {map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "steps"}}}, "step 1: a step cannot be steps"},
		"a bad step":      {map[string]any{"action": "steps", "steps": []any{click, map[string]any{"action": "type"}}}, "step 2: "},
		"off screen":      {map[string]any{"action": "steps", "steps": []any{click, map[string]any{"action": "click", "x": 99999, "y": 2}}}, "step 2: "},
		"steps without":   {map[string]any{"action": "click", "x": 1, "y": 2, "steps": []any{click}}, "steps goes with action steps"},
		"unknown step":    {map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "batch"}}}, "step 1: action must be one of click"},
		"typed too much": {map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "type", "text": strings.Repeat("a", 3000)},
			map[string]any{"action": "type", "text": strings.Repeat("b", 3000)}}}, "together"},
	} {
		f.execs = nil
		tc.args["sandbox_id"] = "sbx-desktop"
		res, _ := desktopCall(t, cs, "gregale_act_sandbox_desktop", tc.args)
		if !res.IsError || !strings.Contains(resultText(res), tc.want) {
			t.Errorf("%s: %s, want %q", name, resultText(res), tc.want)
		}
		if got := execsBut(f); len(got) != 0 {
			t.Errorf("%s: ran %v", name, got)
		}
	}
}

// An image older than amendment 23 refuses act --wait before running
// anything: the step runs alone and the call pauses instead.
func TestActStepsOnAnOlderImage(t *testing.T) {
	f := desktopFake(t)
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); slices.Contains(argv, any("--wait")) {
			return http.StatusOK, map[string]any{"stderr": "gregale-desktop: error: unrecognized arguments: --wait\n", "exit_code": 2}
		}
		return answer(body)
	}
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps", "settle_ms": 0,
		"steps": []any{map[string]any{"action": "click", "x": 10, "y": 20}, map[string]any{"action": "click", "x": 30, "y": 40},
			map[string]any{"action": "key", "keys": []string{"Tab"}}}})
	if res.IsError || string(out["steps_done"]) != "3" {
		t.Fatalf("steps = %v", out)
	}
	// Refused once, --wait is not tried again in the call.
	want := [][]any{{"act", "--settle-ms", "500", "--wait", "--", "click", "10", "20"}, {"click", "10", "20"}, {"click", "30", "40"},
		{"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "key", "--", "Tab"}}
	if got := execsBut(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
}

// With screenshot false, settle_ms waits for the screen after the action
// instead of being refused.
func TestActBlindSettleWaits(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "type", "text": "hi",
		"screenshot": false, "settle_ms": 200})
	if res.IsError || resultImage(res) != nil {
		t.Fatalf("type = %v", out)
	}
	if got := execsBut(f); !reflect.DeepEqual(got, [][]any{{"act", "--settle-ms", "200", "--wait", "--", "type", "--", "hi"}}) {
		t.Fatalf("argvs = %v", got)
	}
	res, _ = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "type", "text": "hi",
		"screenshot": false, "tree": true})
	if !res.IsError {
		t.Fatal("tree went without a screenshot")
	}
}

// A last step that ran but whose screen could not be read is done: the call
// answers screenshot_error, not a failed step the agent would run again.
func TestActStepsLastScreenFailureIsNotAFailedStep(t *testing.T) {
	f := desktopFake(t)
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); slices.Contains(argv, any("--print-screenshot")) {
			return http.StatusOK, map[string]any{"stdout": "not json\n", "exit_code": 0}
		}
		return answer(body)
	}
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps",
		"steps": []any{map[string]any{"action": "click", "x": 10, "y": 20}, map[string]any{"action": "key", "keys": []string{"Return"}}}})
	if res.IsError || string(out["done"]) != "true" || string(out["steps_done"]) != "2" || out["failed_step"] != nil ||
		!strings.Contains(stringField(t, out, "screenshot_error"), "unreadable") {
		t.Fatalf("steps = %v", out)
	}
	// One act call keeps answering the error itself.
	res, _ = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "key", "keys": []string{"Return"}})
	if !res.IsError || !strings.Contains(resultText(res), "unreadable") {
		t.Fatalf("one act = %s", resultText(res))
	}
}

// A steps call's steps run in the tool's time less the answer's reserve; a
// step cut off by it is the call's failed step.
func TestActStepsTimeBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stepCtx, stepCancel := desktopStepsContext(ctx)
	defer stepCancel()
	parent, _ := ctx.Deadline()
	if got, _ := stepCtx.Deadline(); parent.Sub(got) != desktopStepsAnswerReserve {
		t.Fatalf("steps deadline %v before the call's, want %v", parent.Sub(got), desktopStepsAnswerReserve)
	}
	if desktopActToolTimeout <= desktopStepsAnswerReserve {
		t.Fatal("the act tool leaves the steps no time")
	}
	stepCancel()
	cause := errors.New("exec: context canceled")
	err := desktopStepTimedOut(ctx, stepCtx, 2, cause)
	var in *inputError
	if !errors.As(err, &in) || in.code != "desktop_timeout" || !strings.Contains(in.message, "step 3") {
		t.Fatalf("timed out step = %v", err)
	}
	cancel()
	if err := desktopStepTimedOut(ctx, stepCtx, 2, cause); !errors.Is(err, cause) {
		t.Fatalf("with the call's time gone too = %v", err)
	}
}

func TestDesktopWaitUnknownOnlyMatchesTheRefusedFlag(t *testing.T) {
	for msg, want := range map[string]bool{
		"error: unrecognized arguments: --wait":              true,
		"act: error: unrecognized arguments: --wait  ":       true,
		"launch: no such program --wait":                     false,
		"error: unrecognized arguments: --wait --frobnicate": false,
	} {
		if got := desktopWaitUnknown(invalid("invalid_argument", msg)); got != want {
			t.Errorf("%q: %v, want %v", msg, got, want)
		}
	}
}

// The steps field's description names api.SandboxDesktopActionStepsMax.
func TestActStepsDescriptionNamesTheLimit(t *testing.T) {
	field, _ := reflect.TypeFor[actSandboxDesktopArgs]().FieldByName("Steps")
	if want := fmt.Sprintf("up to %d actions", api.SandboxDesktopActionStepsMax); !strings.Contains(field.Tag.Get("jsonschema"), want) {
		t.Fatalf("steps description %q does not say %q", field.Tag.Get("jsonschema"), want)
	}
}
