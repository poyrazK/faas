package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const runSandboxSession = "99999999-9999-9999-9999-999999999999"

// runSandboxFixture is a handler whose run may call gregale_sandbox and
// has opened runSandboxSession with it, and runBrowserSession with
// gregale_browser.
type runSandboxFixture struct {
	*runCallFixture
	sessions *fakeBrowserSessions
	opens    []agentstore.ExecOpen
	acts     []string
	execs    []*api.SandboxExecAction
	refuse   *api.Problem
}

func newRunSandboxFixture() *runSandboxFixture {
	f := &runSandboxFixture{runCallFixture: newRunCallFixture(), sessions: &fakeBrowserSessions{threads: map[string]agentstore.SandboxThread{
		runSandboxSession: {State: "ready", Exec: true}, runBrowserSession: {State: "ready"}, otherRunsSession: {State: "ready", Exec: true}}}}
	f.runs.policy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_sandbox", Mode: api.AgentCapabilityAllow}}}
	f.runs.sessions = map[string]string{runSandboxSession: agenttools.NameSandbox, runBrowserSession: agenttools.NameBrowser}
	f.h.BrowserSessions = f.sessions
	f.h.RunExecOpen = func(_ context.Context, _ state.Account, open agentstore.ExecOpen, call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem) {
		if f.refuse != nil {
			return agentstore.Sandbox{}, false, f.refuse
		}
		f.opens, f.admitted = append(f.opens, open), append(f.admitted, call)
		return agentstore.Sandbox{ID: runSandboxSession}, f.existing, nil
	}
	f.h.RunSessionAct = func(_ context.Context, _ state.Account, call agentstore.RunToolCall, sessionID, kind string,
		args agentstore.SandboxActionArgs) (int, bool, *api.Problem) {
		if f.refuse != nil {
			return 0, false, f.refuse
		}
		f.acts, f.execs = append(f.acts, fmt.Sprintf("%s %s %s", call.CallID, sessionID, kind)), append(f.execs, args.Exec)
		return 4, f.existing, nil
	}
	return f
}

func runSandboxBody(arguments string) []byte {
	return runCallBody(func(r *api.AgentRunToolCallRequest) {
		r.Tool, r.Arguments = "gregale_sandbox", json.RawMessage(arguments)
	})
}

// adr: 20261027090016 amendment 4 — open admits an exec session linked to
// the run and its call; the listing of its workspace is the call's result.
func TestRunCallOpensASandbox(t *testing.T) {
	f := newRunSandboxFixture()
	w := f.post(runSandboxBody(`{"action":"open","image":"python:3.12-slim","network":"none","ram_mb":1024,"lifetime_s":600}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got != (api.AgentRunToolCall{SandboxID: runSandboxSession, ActionSeq: 1}) {
		t.Fatalf("open = %d %s", w.Code, w.Body)
	}
	if len(f.opens) != 1 || f.opens[0].Image != "python:3.12-slim" || f.opens[0].Network != "none" || f.opens[0].RAMMB != 1024 ||
		f.opens[0].LifetimeS != 600 || len(f.opens[0].Credentials) != 0 || f.admitted[0].Tool != "gregale_sandbox" ||
		f.admitted[0].CallID != "call-1" || f.admitted[0].Run.RunID != runCallRun {
		t.Fatalf("admitted %+v as %+v", f.admitted, f.opens)
	}
	if len(f.audits) != 1 || f.audits[0]["run_id"] != runCallRun || f.audits[0]["sandbox_id"] != runSandboxSession ||
		f.audits[0]["tool"] != "gregale_sandbox" {
		t.Fatalf("audits %+v", f.audits)
	}
	audit, _ := json.Marshal(f.audits)
	if strings.Contains(w.Body.String(), runCallLease) || strings.Contains(string(audit), runCallLease) {
		t.Fatalf("the lease token leaked: %s / %s", w.Body, audit)
	}
	f = newRunSandboxFixture()
	f.existing = true
	if w = f.post(runSandboxBody(`{"action":"open"}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"existing":true`) ||
		len(f.audits) != 0 {
		t.Fatalf("a retried open = %d %s, audits %+v", w.Code, w.Body, f.audits)
	}
}

// An exec is bounded by what the gateway can wait for: the plan's
// AgentRunToolExecTimeoutSec is its default and its most.
func TestRunCallSandboxExecTimeout(t *testing.T) {
	limit := api.AgentRunToolExecTimeoutSec[api.PlanPro.PlanIndex()]
	session := `"session_id":"` + runSandboxSession + `"`
	for name, tc := range map[string]struct {
		timeout string
		want    int
	}{"the default": {"", limit}, "a shorter one": {`,"timeout_s":7`, 7}, "the most": {fmt.Sprintf(`,"timeout_s":%d`, limit), limit}} {
		f := newRunSandboxFixture()
		w := f.post(runSandboxBody(`{"action":"exec",` + session + `,"shell":"make test"` + tc.timeout + `}`))
		var got api.AgentRunToolCall
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
			got != (api.AgentRunToolCall{SandboxID: runSandboxSession, ActionSeq: 4}) {
			t.Fatalf("%s: exec = %d %s", name, w.Code, w.Body)
		}
		if len(f.acts) != 1 || f.acts[0] != "call-1 "+runSandboxSession+" "+api.SandboxExecActionExec || f.execs[0] == nil ||
			f.execs[0].Shell != "make test" || f.execs[0].TimeoutS != tc.want {
			t.Fatalf("%s: recorded %v as %+v, want a timeout of %d", name, f.acts, f.execs[0], tc.want)
		}
	}
	f := newRunSandboxFixture()
	w := f.post(runSandboxBody(fmt.Sprintf(`{"action":"exec",%s,"shell":"sleep 500","timeout_s":%d}`, session, limit+1)))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "AgentRunToolExecTimeoutSec") || len(f.acts) != 0 {
		t.Fatalf("an exec longer than the gateway waits: %d %s", w.Code, w.Body)
	}
}

func TestRunCallSandboxFilesAndClose(t *testing.T) {
	session := `"session_id":"` + runSandboxSession + `"`
	for action, kind := range map[string]string{"read_file": api.SandboxExecActionFileRead, "list_files": api.SandboxExecActionFileList,
		"write_file": api.SandboxExecActionFileWrite} {
		f := newRunSandboxFixture()
		args := `{"action":"` + action + `",` + session + `,"path":"notes.txt"}`
		if action == "write_file" {
			args = `{"action":"write_file",` + session + `,"path":"notes.txt","content":"aGk=","encoding":"base64"}`
		}
		if w := f.post(runSandboxBody(args)); w.Code != http.StatusOK || len(f.acts) != 1 || !strings.HasSuffix(f.acts[0], " "+kind) ||
			f.execs[0].Path != "notes.txt" || f.execs[0].TimeoutS != 0 || action == "write_file" && string(f.execs[0].Content) != "hi" {
			t.Errorf("%s: %d %s, recorded %v %+v", action, w.Code, w.Body, f.acts, f.execs)
		}
	}
	f := newRunSandboxFixture()
	w := f.post(runSandboxBody(`{"action":"close",` + session + `}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.ActionSeq != 0 ||
		got.Result != `{"action":"close","closed":true,"session_id":"`+runSandboxSession+`"}` {
		t.Fatalf("close = %d %s", w.Code, w.Body)
	}
	if len(f.sessions.closed) != 1 || f.sessions.closed[0] != runSandboxSession || len(f.acts) != 0 {
		t.Fatalf("closed %v, acted %v", f.sessions.closed, f.acts)
	}
}

// No argument a run sends can name a session it did not open with this
// tool: another run's, its own browser's, and one that does not exist are
// refused with the same words, and nothing is recorded or closed.
func TestRunCallSandboxCannotNameAnotherSession(t *testing.T) {
	missing := "77777777-7777-7777-7777-777777777777"
	for _, action := range []string{"exec", "read_file", "write_file", "list_files", "close"} {
		refusals := map[string]string{}
		for name, id := range map[string]string{"another run's": otherRunsSession, "a missing": missing, "its own browser": runBrowserSession} {
			f := newRunSandboxFixture()
			args := map[string]any{"action": action, "session_id": id}
			switch action {
			case "exec":
				args["shell"] = "id"
			case "read_file", "write_file":
				args["path"] = "a"
			}
			raw, _ := json.Marshal(args)
			w := f.post(runSandboxBody(string(raw)))
			if w.Code != http.StatusBadRequest || problemCode(t, w) != api.CodeValidation || len(f.acts) != 0 || len(f.sessions.closed) != 0 {
				t.Errorf("%s on %s session: %d %s; acted %v, closed %v", action, name, w.Code, w.Body, f.acts, f.sessions.closed)
			}
			refusals[name] = strings.ReplaceAll(w.Body.String(), id, "ID")
		}
		if refusals["another run's"] != refusals["a missing"] || refusals["a missing"] != refusals["its own browser"] {
			t.Errorf("%s: a run can tell the sessions apart: %v", action, refusals)
		}
	}
	// And the browser tool does not drive a sandbox session.
	b := newRunBrowserFixture()
	b.runs.sessions[runSandboxSession] = agenttools.NameSandbox
	b.sessions.threads[runSandboxSession] = agentstore.SandboxThread{State: "ready", Exec: true}
	if w := b.post(runBrowserBody(`{"action":"snapshot","session_id":"` + runSandboxSession + `"}`)); w.Code != http.StatusBadRequest ||
		len(b.acts) != 0 {
		t.Fatalf("gregale_browser on a sandbox session: %d %s", w.Code, w.Body)
	}
}

func TestRunCallSandboxRefusals(t *testing.T) {
	session := `"session_id":"` + runSandboxSession + `"`
	cases := map[string]string{
		"no action":              `{"shell":"id"}`,
		"an unknown action":      `{"action":"reboot",` + session + `}`,
		"an unknown argument":    `{"action":"exec",` + session + `,"shell":"id","thread":"t"}`,
		"exec without a session": `{"action":"exec","shell":"id"}`,
		"credentials on open":    `{"action":"open","credentials":[{"env":"TOKEN","hosts":["api.example.com"],"group":"prod","key":"token"}]}`,
		"empty credentials":      `{"action":"open","credentials":[]}`,
		"open's fields on exec":  `{"action":"exec",` + session + `,"shell":"id","image":"alpine:3"}`,
		"both argv and shell":    `{"action":"exec",` + session + `,"shell":"id","argv":["id"]}`,
		"a write past 4 KiB":     `{"action":"write_file",` + session + `,"path":"a","content":"` + strings.Repeat("x", 5000) + `"}`,
		"not an object":          `"open"`,
		"checkpoint":             `{"action":"checkpoint",` + session + `}`,
		"list_checkpoints":       `{"action":"list_checkpoints"}`,
		"restore":                `{"action":"restore","checkpoint_id":"6f1d2c1e-8a5b-4c3d-9e7f-0a1b2c3d4e5f"}`,
		"fork":                   `{"action":"fork","checkpoint_id":"6f1d2c1e-8a5b-4c3d-9e7f-0a1b2c3d4e5f"}`,
		"a cursor on open":       `{"action":"open","before":"6f1d2c1e-8a5b-4c3d-9e7f-0a1b2c3d4e5f"}`,
	}
	for name, args := range cases {
		f := newRunSandboxFixture()
		w := f.post(runSandboxBody(args))
		if w.Code != http.StatusBadRequest || problemCode(t, w) != api.CodeValidation || len(f.opens)+len(f.acts)+len(f.sessions.closed) != 0 {
			t.Errorf("%s: %d %s; opened %d, acted %v", name, w.Code, w.Body, len(f.opens), f.acts)
		}
	}
	f := newRunSandboxFixture()
	f.sessions.threads[runSandboxSession] = agentstore.SandboxThread{State: "expired", Exec: true}
	if w := f.post(runSandboxBody(`{"action":"list_files",` + session + `}`)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "the session ended") || len(f.acts) != 0 {
		t.Fatalf("an ended session: %d %s", w.Code, w.Body)
	}
	for _, args := range []string{`{"action":"open"}`, `{"action":"list_files",` + session + `}`} {
		f = newRunSandboxFixture()
		f.refuse = api.ErrAgentLimit(api.PlanPro, "AgentRunToolSessionsMax", 2, 3)
		if w := f.post(runSandboxBody(args)); w.Code != f.refuse.Status || problemCode(t, w) != api.CodeAgentLimit || len(f.audits) != 0 {
			t.Fatalf("a plan limit on %s: %d %s", args, w.Code, w.Body)
		}
	}
	// A policy that lists only gregale_browser does not open a sandbox.
	f = newRunSandboxFixture()
	f.runs.policy.Tools[0].Name = "gregale_browser"
	if w := f.post(runSandboxBody(`{"action":"open"}`)); w.Code != http.StatusForbidden || len(f.opens) != 0 {
		t.Fatalf("a policy without the tool: %d %s", w.Code, w.Body)
	}
	// A control plane with exec sessions off answers capacity_unavailable.
	f = newRunSandboxFixture()
	f.h.RunExecOpen = nil
	if w := f.post(runSandboxBody(`{"action":"open"}`)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("without an opener: %d %s", w.Code, w.Body)
	}
}
