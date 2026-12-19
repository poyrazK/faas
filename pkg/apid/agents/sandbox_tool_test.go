// adr: 20261207200000 §1–§4 — gregale_sandbox opens a session only for the
// app's own credential, runs exec and file actions only on a live
// gregale_sandbox session of the calling thread, and answers each action once
// with a result that fits one inbox message and keeps the output's end.
package agents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeExecOpen struct {
	calls int
	open  agentstore.ExecOpen
	call  agentstore.SandboxTaskCall
	prob  *api.Problem
}

func newSandboxFixture(t *testing.T) (*callbackFixture, *fakeExecOpen, *fakeBrowserSessions) {
	t.Helper()
	f, _, sessions := newBrowserFixture(t)
	sessions.threads["sbx-exec"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1, Exec: true}
	sessions.threads["sbx-exec-other"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-2", Actions: 1, Exec: true}
	sessions.threads["sbx-exec-ended"] = agentstore.SandboxThread{State: "closed", EndpointID: "ep-1", ThreadID: "t-1", Actions: 2, Exec: true}
	sessions.threads["sbx-exec-full"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Exec: true,
		Actions: api.SandboxExecActionsMax[api.PlanPro.PlanIndex()]}
	open := &fakeExecOpen{}
	f.h.ExecOpen = func(_ context.Context, _ state.Account, o agentstore.ExecOpen, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
		open.calls++
		open.open, open.call = o, call
		if open.prob != nil {
			return agentstore.Sandbox{}, false, open.prob
		}
		return agentstore.Sandbox{ID: "sbx-new"}, false, nil
	}
	return f, open, sessions
}

func sandboxInvocation(token, thread, id string, args any) map[string]any {
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_sandbox"
	return inv
}

func TestSandboxToolIsListedOnlyWhenOn(t *testing.T) {
	f, _, _ := newBrowserFixture(t)
	if hasTool(t, f, "gregale_sandbox") {
		t.Fatal("gregale_sandbox listed with its switch off")
	}
	f.h.ExecOpen = func(context.Context, state.Account, agentstore.ExecOpen, agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
		return agentstore.Sandbox{}, false, nil
	}
	if !hasTool(t, f, "gregale_sandbox") {
		t.Fatal("gregale_sandbox not listed with its switch on")
	}
}

func hasTool(t *testing.T, f *callbackFixture, name string) bool {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest(http.MethodGet, "/v1/agent-tools/.well-known/rap-toolset", nil))
	var manifest struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest: %v %s", err, w.Body)
	}
	for _, tool := range manifest.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func TestSandboxOpensAndActsForItsThread(t *testing.T) {
	f, open, sessions := newSandboxFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	openArgs := map[string]any{"action": "open", "image": "python:3.13-slim", "network": "web", "ram_mb": 1024, "lifetime_s": 900}
	if code := f.invoke(t, sandboxInvocation(token, "t-1", "call_1", openArgs)); code != http.StatusUnauthorized || open.calls != 0 {
		t.Fatalf("the callback URL alone: invoke = %d, opened %d", code, open.calls)
	}
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, sandboxInvocation(token, "t-1", "call_1", openArgs), &caller); code != http.StatusOK {
		t.Fatalf("open = %d", code)
	}
	if want := (agentstore.ExecOpen{Image: "python:3.13-slim", Network: "web", RAMMB: 1024, LifetimeS: 900}); !reflect.DeepEqual(open.open, want) ||
		open.call.ToolCallID != "call_1" || open.call.ThreadID != "t-1" || len(f.inbox.messages) != 0 {
		t.Fatalf("open %+v, inbox %d", open, len(f.inbox.messages))
	}
	steps := []struct {
		args map[string]any
		kind string
		want api.SandboxExecAction
	}{
		{map[string]any{"action": "exec", "session_id": "sbx-exec", "argv": []string{"go", "test", "./..."}, "workdir": "/workspace/app",
			"env": map[string]string{"CI": "1"}, "timeout_s": 300},
			api.SandboxExecActionExec, api.SandboxExecAction{Argv: []string{"go", "test", "./..."}, Workdir: "/workspace/app", Env: map[string]string{"CI": "1"}, TimeoutS: 300}},
		{map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": "ls | wc -l"},
			api.SandboxExecActionExec, api.SandboxExecAction{Shell: "ls | wc -l"}},
		{map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": "app/main.py", "content": "print(1)\n", "mode": 420},
			api.SandboxExecActionFileWrite, api.SandboxExecAction{Path: "app/main.py", Content: []byte("print(1)\n"), Mode: 420}},
		{map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": "blob", "content": "AAEC", "encoding": "base64"},
			api.SandboxExecActionFileWrite, api.SandboxExecAction{Path: "blob", Content: []byte{0, 1, 2}}},
		{map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": "empty"},
			api.SandboxExecActionFileWrite, api.SandboxExecAction{Path: "empty", Content: []byte{}}},
		// The largest write, with a long path, still fits the row's args
		// in base64; a shell line of redirections is not over-counted.
		{map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": strings.Repeat("p", 1000),
			"content": strings.Repeat("c", api.SandboxExecWriteMaxBytes)},
			api.SandboxExecActionFileWrite, api.SandboxExecAction{Path: strings.Repeat("p", 1000),
				Content: []byte(strings.Repeat("c", api.SandboxExecWriteMaxBytes))}},
		{map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": strings.Repeat("a>b&&", 200)},
			api.SandboxExecActionExec, api.SandboxExecAction{Shell: strings.Repeat("a>b&&", 200)}},
		{map[string]any{"action": "read_file", "session_id": "sbx-exec", "path": "app/main.py"},
			api.SandboxExecActionFileRead, api.SandboxExecAction{Path: "app/main.py"}},
		{map[string]any{"action": "list_files", "session_id": "sbx-exec", "path": "app", "depth": 2},
			api.SandboxExecActionFileList, api.SandboxExecAction{Path: "app", Depth: 2}},
	}
	for i, step := range steps {
		if code := f.invokeAs(t, sandboxInvocation(token, "t-1", "call_s"+string(rune('a'+i)), step.args), &caller); code != http.StatusOK {
			t.Fatalf("step %d = %d", i, code)
		}
		got := sessions.actions[len(sessions.actions)-1]
		if got.SessionID != "sbx-exec" || got.Kind != step.kind || got.Args.Exec == nil || !reflect.DeepEqual(*got.Args.Exec, step.want) {
			t.Fatalf("step %d recorded %+v %+v", i, got, got.Args.Exec)
		}
	}
	if len(sessions.actions) != len(steps) || len(f.inbox.messages) != 0 {
		t.Fatalf("actions %d, inbox %d", len(sessions.actions), len(f.inbox.messages))
	}
	if code := f.invokeAs(t, sandboxInvocation(token, "t-1", "call_c", map[string]any{"action": "close", "session_id": "sbx-exec"}), &caller); code != http.StatusOK {
		t.Fatalf("close = %d", code)
	}
	if len(sessions.closed) != 1 || sessions.closed[0] != "sbx-exec" || len(f.inbox.messages) != 1 ||
		!strings.Contains(resultText(t, f.inbox.messages[0]), `"closed":true`) {
		t.Fatalf("closed %v, inbox %d", sessions.closed, len(f.inbox.messages))
	}
}

func TestSandboxRefusalsAreToolResults(t *testing.T) {
	f, open, sessions := newSandboxFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	big := strings.Repeat("x", api.SandboxExecWriteMaxBytes+1)
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"unknown field", map[string]any{"action": "exec", "session_id": "sbx-exec", "cmd": "ls"}, "gregale_sandbox: arguments must be an object"},
		{"unknown action", map[string]any{"action": "spawn", "session_id": "sbx-exec"}, "gregale_sandbox: action must be open, exec"},
		{"no session", map[string]any{"action": "exec", "shell": "ls"}, "gregale_sandbox: exec needs the session_id"},
		{"checkpoint needs session", map[string]any{"action": "checkpoint"}, "gregale_sandbox: checkpoint needs the session_id"},
		{"checkpoint cannot change path", map[string]any{"action": "checkpoint", "session_id": "sbx-exec", "path": "subdir"}, "gregale_sandbox: checkpoint takes only session_id"},
		{"checkpoint foreign", map[string]any{"action": "checkpoint", "session_id": "sbx-exec-other"}, "gregale_sandbox: no sandbox session"},
		{"checkpoint ended", map[string]any{"action": "checkpoint", "session_id": "sbx-exec-ended"}, "gregale_sandbox: the session ended"},
		{"no checkpoint on open", map[string]any{"action": "open", "checkpoint_id": changeID}, "gregale_sandbox: checkpoint_id is only for restore and fork"},
		{"no raw snapshot", map[string]any{"action": "restore", "snapshot_id": changeID}, "gregale_sandbox: arguments must be an object"},
		{"malformed restore", map[string]any{"action": "restore", "checkpoint_id": "missing"}, "gregale_sandbox: restore needs a checkpoint_id"},
		{"restore with session", map[string]any{"action": "restore", "checkpoint_id": changeID, "session_id": "sbx-exec"}, "gregale_sandbox: restore needs a checkpoint_id"},
		{"fork with overrides", map[string]any{"action": "fork", "checkpoint_id": changeID, "network": "web"}, "gregale_sandbox: fork needs a checkpoint_id"},
		{"invalid cursor", map[string]any{"action": "list_checkpoints", "before": "bad"}, "gregale_sandbox: list_checkpoints takes only"},
		{"open field later", map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": "ls", "network": "web"}, "gregale_sandbox: preset, image, template"},
		{"exec field on open", map[string]any{"action": "open", "shell": "ls"}, "gregale_sandbox: open takes preset"},
		{"exec field on close", map[string]any{"action": "close", "session_id": "sbx-exec", "shell": "rm -rf build"}, "gregale_sandbox: close takes only session_id"},
		{"argv and shell", map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": "ls", "argv": []string{"ls"}}, "gregale_sandbox: exec needs argv or shell, not both"},
		{"neither", map[string]any{"action": "exec", "session_id": "sbx-exec"}, "gregale_sandbox: exec needs argv or shell, not both"},
		{"timeout over the plan", map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": "ls",
			"timeout_s": api.SandboxExecActionTimeoutSec[api.PlanPro.PlanIndex()] + 1}, "gregale_sandbox: timeout_s must be"},
		{"bad env", map[string]any{"action": "exec", "session_id": "sbx-exec", "shell": "ls", "env": map[string]string{"1X": "a"}}, "gregale_sandbox: env names"},
		{"content too large", map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": "f", "content": big}, "gregale_sandbox: content is at most"},
		{"bad base64", map[string]any{"action": "write_file", "session_id": "sbx-exec", "path": "f", "content": "%%", "encoding": "base64"}, "gregale_sandbox: content is not valid base64"},
		{"content on read", map[string]any{"action": "read_file", "session_id": "sbx-exec", "path": "f", "content": "x"}, "gregale_sandbox: content and encoding are write_file's"},
		{"no path", map[string]any{"action": "read_file", "session_id": "sbx-exec"}, "gregale_sandbox: file_read needs a path"},
		{"deep list", map[string]any{"action": "list_files", "session_id": "sbx-exec", "depth": api.SandboxExecListDepthMax + 1}, "gregale_sandbox: depth must be"},
		{"other thread", map[string]any{"action": "exec", "session_id": "sbx-exec-other", "shell": "ls"}, `gregale_sandbox: no sandbox session "sbx-exec-other" in this thread`},
		{"unknown session", map[string]any{"action": "exec", "session_id": "sbx-none", "shell": "ls"}, `gregale_sandbox: no sandbox session "sbx-none"`},
		{"a browser session", map[string]any{"action": "exec", "session_id": "sbx-1", "shell": "ls"}, `gregale_sandbox: session "sbx-1" was opened by another tool`},
		{"a desktop session", map[string]any{"action": "exec", "session_id": "sbx-desk", "shell": "ls"}, `gregale_sandbox: session "sbx-desk" was opened by another tool`},
		{"ended", map[string]any{"action": "exec", "session_id": "sbx-exec-ended", "shell": "ls"}, "gregale_sandbox: the session ended"},
		{"full", map[string]any{"action": "exec", "session_id": "sbx-exec-full", "shell": "ls"}, "gregale_sandbox: the session ran its"},
	} {
		code := f.invokeAs(t, sandboxInvocation(token, "t-1", "call_r"+strconv.Itoa(i), tc.args), &caller)
		if code != http.StatusOK || len(f.inbox.messages) != i+1 || !strings.HasPrefix(resultText(t, f.inbox.messages[i]), tc.want) {
			got := ""
			if len(f.inbox.messages) > i {
				got = resultText(t, f.inbox.messages[i])
			}
			t.Fatalf("%s: invoke = %d, result %q", tc.name, code, got)
		}
	}
	if len(sessions.actions) != 0 || open.calls != 0 {
		t.Fatalf("a refused call recorded %d actions, %d opens", len(sessions.actions), open.calls)
	}
	// A plan refusal of open is the tool's result too.
	open.prob = api.ErrValidation("name one of preset, image or template")
	n := len(f.inbox.messages)
	if code := f.invokeAs(t, sandboxInvocation(token, "t-1", "call_o", map[string]any{"action": "open", "preset": "ubuntu", "image": "x"}), &caller); code != http.StatusOK ||
		len(f.inbox.messages) != n+1 || !strings.Contains(resultText(t, f.inbox.messages[n]), "name one of preset, image or template") {
		t.Fatalf("open refusal = %d", code)
	}
	// The browser tool refuses a gregale_sandbox session.
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_b", map[string]any{"action": "snapshot", "session_id": "sbx-exec"}), &caller); code != http.StatusOK ||
		!strings.Contains(resultText(t, f.inbox.messages[n+1]), "is a gregale_sandbox session, not a browser") {
		t.Fatalf("browser on an exec session = %d", code)
	}
	f.h.ExecOpen = nil
	f.invokeAs(t, sandboxInvocation(token, "t-1", "call_off", map[string]any{"action": "open"}), &caller)
	if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.HasPrefix(got, "gregale_sandbox: sandbox sessions are not on") {
		t.Fatalf("switched off: %q", got)
	}
}

func TestSandboxActionEndsReachTheirThreadAndFit(t *testing.T) {
	f, _, sessions := newSandboxFixture(t)
	zero, minusOne := 0, -1
	list, _ := json.Marshal(map[string]any{"entries": []map[string]any{{"path": "README.md", "type": "file", "size": 12}}})
	ok, _ := json.Marshal(api.SandboxExecResult{ExitCode: 2, WallTimeMillis: 40, Stdout: "out\n", Stderr: "boom\n"})
	stdout := strings.Repeat("a", 20_000) + "THE-END"
	loud, _ := json.Marshal(api.SandboxExecResult{ExitCode: 1, Stdout: stdout, Stderr: strings.Repeat("e", 3000) + "LAST-ERROR", StdoutDropped: 5})
	read, _ := json.Marshal(api.SandboxExecFileRead{Path: "big.txt", Bytes: 65536, Content: "START" + strings.Repeat("z", 9000), Truncated: true})
	wrote, _ := json.Marshal(api.SandboxExecFileWritten{Path: "a.txt", Bytes: 3})
	ended := actionEnd("e-6", "sbx-exec", "call_6", "exec", 6, nil, "")
	ended.SessionState, ended.OutcomeCode = "expired", "lifetime"
	sessions.ends = []agentstore.SandboxActionEnd{
		actionEnd("e-1", "sbx-exec", "call_1", "file_list", 1, &zero, string(list)),
		actionEnd("e-2", "sbx-exec", "call_2", "exec", 2, &zero, string(ok)),
		actionEnd("e-3", "sbx-exec", "call_3", "exec", 3, &zero, string(loud)),
		actionEnd("e-4", "sbx-exec", "call_4", "file_read", 4, &zero, string(read)),
		actionEnd("e-5", "sbx-exec", "call_5", "file_write", 5, &zero, string(wrote)),
		ended,
		actionEnd("e-7", "sbx-exec", "call_7", "file_read", 7, &minusOne, "not_found: no such file\n"),
		actionEnd("e-8", "sbx-exec", "call_8", "exec", 8, nil, "the action did not finish within its timeout"),
	}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 8 || len(f.inbox.messages) != 8 {
		t.Fatalf("deliver = %d, %v, inbox %d", settled, err, len(f.inbox.messages))
	}
	results := make([]map[string]any, 8)
	for i, m := range f.inbox.messages {
		if len(m.Data) > api.AgentCallbackPayloadMaxBytes {
			t.Fatalf("message %d is %d bytes", i, len(m.Data))
		}
		results[i] = runResult(t, m)
	}
	if r := results[0]; r["action"] != "open" || r["session_id"] != "sbx-exec" || len(r["entries"].([]any)) != 1 ||
		r["result_url"] != "https://api.example.test/v1/sandboxes/sbx-exec/actions/1" {
		t.Fatalf("open %v", r)
	}
	if r := results[1]; r["action"] != "exec" || r["exit_code"] != float64(2) || r["stdout"] != "out\n" || r["stderr"] != "boom\n" || r["error"] != nil {
		t.Fatalf("a failing command is an answer, not an error: %v", r)
	}
	r := results[2]
	if !strings.HasSuffix(r["stdout"].(string), "THE-END") || !strings.HasSuffix(r["stderr"].(string), "LAST-ERROR") ||
		r["stdout_dropped"].(float64) <= 5 || len(r["stdout"].(string)) >= len(stdout) {
		t.Fatalf("long output keeps its end: stdout %d bytes, dropped %v, stderr end %q", len(r["stdout"].(string)), r["stdout_dropped"],
			r["stderr"].(string)[max(0, len(r["stderr"].(string))-12):])
	}
	if r := results[3]; !strings.HasPrefix(r["content"].(string), "START") || r["truncated"] != true || r["bytes"] != float64(65536) {
		t.Fatalf("a large file keeps its start: %v", r["truncated"])
	}
	if r := results[4]; r["action"] != "write_file" || r["path"] != "a.txt" || r["bytes"] != float64(3) {
		t.Fatalf("write %v", r)
	}
	if r := results[5]; r["error"] != "the session ended before the action finished (lifetime)" {
		t.Fatalf("cut short %v", r)
	}
	if r := results[6]; r["action"] != "read_file" || r["error"] != "not_found: no such file" {
		t.Fatalf("an action that could not run %v", r)
	}
	if r := results[7]; r["error"] != "the action did not finish within its timeout" {
		t.Fatalf("agentd's timeout is not a session end: %v", r)
	}
}
