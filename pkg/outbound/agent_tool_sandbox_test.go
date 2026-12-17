package outbound

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

func sandboxTool(admit *fakeAdmitter, actions *fakeActions) *AgentToolSandbox {
	return &AgentToolSandbox{On: true, Apid: admit, Actions: actions, Poll: time.Millisecond}
}

// adr: 20261027090016 amendment 4 — the gateway's gregale_sandbox asks
// apid to admit the run's action, waits for it and returns what it left. A
// command that exits non-zero is the command's result, not the tool's
// error.
func TestAgentToolSandboxReturnsTheExec(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 3}}
	actions := &fakeActions{live: 1, end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionExec, Seq: 3, ExitCode: exit(0),
		Output: []byte(`{"exit_code":2,"wall_time_ms":40,"stdout":"","stderr":"ls: no such file\n"}`)}}
	args := json.RawMessage(`{"action":"exec","session_id":"sb-1","shell":"ls /nope"}`)
	text, isError, err := sandboxTool(admit, actions).Call(context.Background(), browseTestRun, args)
	if err != nil || isError {
		t.Fatalf("call = %q, %v, %v", text, isError, err)
	}
	var result agenttools.SandboxResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "sb-1" || result.Action != "exec" || result.Seq != 3 || result.ExitCode == nil || *result.ExitCode != 2 ||
		result.Stderr != "ls: no such file\n" || result.ResultURL != "" || result.Error != "" {
		t.Fatalf("result = %s", text)
	}
	if !reflect.DeepEqual(actions.reads, []string{"run-1/sb-1/3", "run-1/sb-1/3"}) {
		t.Fatalf("action reads = %v", actions.reads)
	}
	req := admit.got[0]
	if len(admit.got) != 1 || req.Tool != agenttools.NameSandbox || req.Run.RunID != "run-1" || req.Run.LeaseToken != browseTestLease ||
		string(req.Arguments) != string(args) || len(req.CallID) != 32 {
		t.Fatalf("request = %+v", req)
	}
	if strings.Contains(text, browseTestLease) {
		t.Fatal("the result carries the run's lease")
	}
}

func TestAgentToolSandboxResultsTheAgentSees(t *testing.T) {
	late, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	gone, stop := context.WithCancel(context.Background())
	stop()
	admitted := api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 1}
	closed := `{"action":"close","closed":true,"session_id":"sb-1"}`
	tests := []struct {
		name    string
		ctx     context.Context
		admit   *fakeAdmitter
		actions *fakeActions
		want    string
		isError bool
	}{
		{"open lists the workspace", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionFileList, Seq: 1, ExitCode: exit(0),
				Output: []byte(`{"entries":[{"path":"README.md"}]}`)}},
			`{"session_id":"sb-1","action":"open","seq":1,"entries":[{"path":"README.md"}]}`, false},
		{"close answers at once", context.Background(), &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", Result: closed}},
			&fakeActions{}, closed, false},
		{"apid refuses", context.Background(), &fakeAdmitter{problem: api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Validation failed", "gregale_sandbox: an agent run's sandbox takes no credentials")}, &fakeActions{},
			"gregale_sandbox: Validation failed: gregale_sandbox: an agent run's sandbox takes no credentials", true},
		{"the action failed", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionFileRead, Seq: 2, ExitCode: exit(1),
				Output: []byte("no such file\n")}}, `"error":"no such file"`, true},
		{"agentd ended the action", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionExec, Seq: 2,
				Output: []byte("the action timed out")}}, `"error":"the action timed out"`, true},
		{"the session ended first", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionExec, Seq: 2, OutcomeCode: "run_ended"}},
			`"error":"the session ended before the action finished (run_ended)"`, true},
		{"an answer that is not the kind's JSON", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionExec, Seq: 2, ExitCode: exit(0),
				Output: []byte("not json")}}, `"error":"the action's answer could not be read"}`, true},
		{"the call's time ran out", late, &fakeAdmitter{call: admitted}, &fakeActions{live: 1 << 30}, `"session_id":"sb-1"`, true},
		{"the request went away", gone, &fakeAdmitter{call: admitted}, &fakeActions{live: 1 << 30},
			`"error":"the call was cancelled; the action may still finish"`, true},
		{"the request went away while admitting", gone, &fakeAdmitter{err: context.Canceled}, &fakeActions{},
			"gregale_sandbox: the call was cancelled", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, isError, err := sandboxTool(tc.admit, tc.actions).Call(tc.ctx, browseTestRun, json.RawMessage(`{"action":"open"}`))
			if err != nil || isError != tc.isError || !strings.Contains(text, tc.want) {
				t.Fatalf("call = %q, %v, %v; want %q, error %v", text, isError, err, tc.want, tc.isError)
			}
			if strings.Contains(text, "result_url") {
				t.Fatalf("the result points at a URL a run cannot read: %s", text)
			}
			if (tc.admit.problem != nil || tc.admit.call.Result != "") && len(tc.actions.reads) != 0 {
				t.Fatal("a call that needed no action read one")
			}
		})
	}
}

// Long output keeps its end, where the error is, and says how much it left
// out.
func TestAgentToolSandboxResultFitsTheCap(t *testing.T) {
	out, _ := json.Marshal(api.SandboxExecResult{ExitCode: 1, Stdout: strings.Repeat("o", api.AgentCapabilityResultMaxBytes) + "THE END",
		Stderr: "boom"})
	tool := sandboxTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 2}},
		&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: api.SandboxExecActionExec, Seq: 2, ExitCode: exit(0), Output: out}})
	text, isError, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"exec","session_id":"sb-1","shell":"x"}`))
	if err != nil || isError || len(text) > api.AgentCapabilityResultMaxBytes {
		t.Fatalf("call = %d bytes, %v, %v; the cap is %d", len(text), isError, err, api.AgentCapabilityResultMaxBytes)
	}
	var result agenttools.SandboxResult
	if err := json.Unmarshal([]byte(text), &result); err != nil || !strings.HasSuffix(result.Stdout, "THE END") || result.Stderr != "boom" ||
		result.StdoutDropped == 0 || int(result.StdoutDropped)+len(result.Stdout) != api.AgentCapabilityResultMaxBytes+len("THE END") {
		t.Fatalf("result: %d bytes of stdout, %d dropped, stderr %q, %v", len(result.Stdout), result.StdoutDropped, result.Stderr, err)
	}
}

// The gateway declares nothing of its own for the tool, and its timeout
// leaves room for the longest exec it admits.
func TestAgentToolSandboxIsTheCatalogs(t *testing.T) {
	tool := &AgentToolSandbox{}
	declared := agenttools.SandboxGateway()
	if tool.Name() != declared.Name || tool.Name() != api.AgentCapabilitySandbox ||
		!reflect.DeepEqual(tool.InputSchema(), declared.InputSchema) || tool.Description() != declared.GatewayDescription ||
		tool.Description() == "" || declared.Class != agenttools.ClassCall {
		t.Fatalf("the gateway's %s is not the catalog's", tool.Name())
	}
	if !slices.Contains(api.AgentCapabilityTools, tool.Name()) {
		t.Fatal("no policy can name the tool")
	}
	for name, off := range map[string]*AgentToolSandbox{"nil": nil, "switched off": {Apid: &fakeAdmitter{}, Actions: &fakeActions{}},
		"no apid": {On: true, Actions: &fakeActions{}}, "no store": {On: true, Apid: &fakeAdmitter{}}} {
		if off.Enabled() {
			t.Errorf("a tool with %s is listed", name)
		}
	}
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
		exec := time.Duration(api.AgentRunToolExecTimeoutSec[plan.PlanIndex()]) * time.Second
		task := time.Duration(api.SandboxTaskTimeoutSec[plan.PlanIndex()]+api.AgentCapabilitySessionStartSec) * time.Second
		if got := tool.CallTimeout(plan); got != task || got < exec+10*time.Second {
			t.Errorf("%s: the call's timeout %v leaves no room past an exec of %v", plan, got, exec)
		}
	}
	if tool.CallTimeout(api.PlanFree) != 0 {
		t.Error("Free has a timeout for a tool it does not have")
	}
}
