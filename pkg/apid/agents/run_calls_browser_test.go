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

const (
	runBrowserSession = "55555555-5555-5555-5555-555555555555"
	otherRunsSession  = "66666666-6666-6666-6666-666666666666"
)

// runBrowserFixture is a handler whose run may call gregale_browser and
// has opened runBrowserSession. otherRunsSession is live in the same
// account, opened by another run.
type runBrowserFixture struct {
	*runCallFixture
	sessions *fakeBrowserSessions
	opens    []agentstore.BrowserOpen
	acts     []string
	actCalls []agentstore.RunToolCall
	// problem is what the opener and the actor answer.
	refuse *api.Problem
}

func newRunBrowserFixture() *runBrowserFixture {
	f := &runBrowserFixture{runCallFixture: newRunCallFixture(), sessions: &fakeBrowserSessions{threads: map[string]agentstore.SandboxThread{
		runBrowserSession: {State: "ready"}, otherRunsSession: {State: "ready"}}}}
	f.runs.policy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_browser", Mode: api.AgentCapabilityAllow}}}
	f.runs.sessions = map[string]string{runBrowserSession: agenttools.NameBrowser}
	f.h.BrowserSessions = f.sessions
	f.h.RunBrowserOpen = func(_ context.Context, _ state.Account, open agentstore.BrowserOpen, call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem) {
		if f.refuse != nil {
			return agentstore.Sandbox{}, false, f.refuse
		}
		f.opens, f.admitted = append(f.opens, open), append(f.admitted, call)
		return agentstore.Sandbox{ID: runBrowserSession}, f.existing, nil
	}
	f.h.RunSessionAct = func(_ context.Context, _ state.Account, call agentstore.RunToolCall, sessionID, kind string,
		args agentstore.SandboxActionArgs) (int, bool, *api.Problem) {
		if f.refuse != nil {
			return 0, false, f.refuse
		}
		raw, _ := json.Marshal(args)
		f.acts, f.actCalls = append(f.acts, fmt.Sprintf("%s %s %s", sessionID, kind, raw)), append(f.actCalls, call)
		return 7, f.existing, nil
	}
	return f
}

func runBrowserBody(arguments string) []byte {
	return runCallBody(func(r *api.AgentRunToolCallRequest) {
		r.Tool, r.Arguments = "gregale_browser", json.RawMessage(arguments)
	})
}

// adr: 20261027090016 amendment 4 — open admits a session linked to the
// run and its call; the session's first action is the call's result.
func TestRunCallOpensABrowser(t *testing.T) {
	f := newRunBrowserFixture()
	w := f.post(runBrowserBody(`{"action":"open","url":"https://example.com/","locale":"de-DE","max_actions":20}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got != (api.AgentRunToolCall{SandboxID: runBrowserSession, ActionSeq: 1}) {
		t.Fatalf("open = %d %s", w.Code, w.Body)
	}
	want := agentstore.RunToolCall{Run: agentstore.RunCaller{AccountID: runCallAccount, RunID: runCallRun, LeaseToken: runCallLease,
		AgentID: runCallAgent, AgentVersion: 3}, CallID: "call-1", Tool: "gregale_browser"}
	if len(f.admitted) != 1 || f.admitted[0] != want || f.opens[0].URL != "https://example.com/" || f.opens[0].Locale != "de-DE" ||
		f.opens[0].MaxActions != 20 {
		t.Fatalf("admitted %+v as %+v", f.admitted, f.opens)
	}
	if len(f.audits) != 1 || f.audits[0]["run_id"] != runCallRun || f.audits[0]["sandbox_id"] != runBrowserSession ||
		f.audits[0]["tool"] != "gregale_browser" {
		t.Fatalf("audits %+v", f.audits)
	}
	audit, _ := json.Marshal(f.audits)
	if strings.Contains(w.Body.String(), runCallLease) || strings.Contains(string(audit), runCallLease) {
		t.Fatalf("the lease token leaked: %s / %s", w.Body, audit)
	}

	// A retried open answers the same session and is not audited again.
	f = newRunBrowserFixture()
	f.existing = true
	w = f.post(runBrowserBody(`{"action":"open","url":"https://example.com/"}`))
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || !got.Existing || got.ActionSeq != 1 ||
		len(f.audits) != 0 {
		t.Fatalf("a retried open = %d %s, audits %+v", w.Code, w.Body, f.audits)
	}
}

// An action on a session the run opened is recorded as the session's next
// action, under the call's ID; the route answers its sequence number.
func TestRunCallActsOnItsBrowser(t *testing.T) {
	f := newRunBrowserFixture()
	w := f.post(runBrowserBody(`{"action":"type","session_id":"` + runBrowserSession + `","ref":3,"text":"hello","submit":true}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got != (api.AgentRunToolCall{SandboxID: runBrowserSession, ActionSeq: 7}) {
		t.Fatalf("type = %d %s", w.Code, w.Body)
	}
	if len(f.acts) != 1 || !strings.HasPrefix(f.acts[0], runBrowserSession+" type ") || !strings.Contains(f.acts[0], `"hello"`) ||
		f.actCalls[0].CallID != "call-1" || f.actCalls[0].Run.RunID != runCallRun {
		t.Fatalf("recorded %v for %+v", f.acts, f.actCalls)
	}
	if len(f.opens) != 0 || len(f.sessions.closed) != 0 {
		t.Fatalf("an action opened %d sessions and closed %v", len(f.opens), f.sessions.closed)
	}
}

// close ends the run's session and answers at once: there is no action to
// wait for.
func TestRunCallClosesItsBrowser(t *testing.T) {
	f := newRunBrowserFixture()
	w := f.post(runBrowserBody(`{"action":"close","session_id":"` + runBrowserSession + `"}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.SandboxID != runBrowserSession ||
		got.ActionSeq != 0 || got.Result != `{"action":"close","closed":true,"session_id":"`+runBrowserSession+`"}` {
		t.Fatalf("close = %d %s", w.Code, w.Body)
	}
	if len(f.sessions.closed) != 1 || f.sessions.closed[0] != runBrowserSession || len(f.acts) != 0 {
		t.Fatalf("closed %v, acted %v", f.sessions.closed, f.acts)
	}

	// The gateway tries a close again when apid's answer was lost: the
	// session has ended by then, and the retry still answers closed.
	f = newRunBrowserFixture()
	f.sessions.threads[runBrowserSession] = agentstore.SandboxThread{State: "closed"}
	w = f.post(runBrowserBody(`{"action":"close","session_id":"` + runBrowserSession + `"}`))
	got = api.AgentRunToolCall{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got.Result != `{"action":"close","closed":true,"session_id":"`+runBrowserSession+`"}` {
		t.Fatalf("a retried close = %d %s", w.Code, w.Body)
	}
}

// No argument a run sends can name a session it did not open: another
// run's live session, one another tool opened and one that does not exist
// are refused with the same words, and nothing is recorded or closed.
func TestRunCallCannotNameAnotherRunsSession(t *testing.T) {
	missing := "77777777-7777-7777-7777-777777777777"
	sandboxTools := "88888888-8888-8888-8888-888888888888"
	refusals := map[string]string{}
	for _, action := range []string{"click", "snapshot", "network", "close", "navigate", "tab_close"} {
		for name, id := range map[string]string{"another run's": otherRunsSession, "a missing": missing, "another tool's": sandboxTools,
			"not an ID": "../" + runBrowserSession, "none": ""} {
			f := newRunBrowserFixture()
			f.runs.sessions[sandboxTools] = "gregale_sandbox"
			f.sessions.threads[sandboxTools] = agentstore.SandboxThread{State: "ready"}
			args, _ := json.Marshal(map[string]any{"action": action, "session_id": id, "ref": 1, "url": "https://example.com/", "tab": 1})
			w := f.post(runBrowserBody(string(args)))
			if w.Code != http.StatusBadRequest || problemCode(t, w) != api.CodeValidation || len(f.acts) != 0 || len(f.sessions.closed) != 0 ||
				len(f.opens) != 0 {
				t.Errorf("%s on %s session: %d %s; acted %v, closed %v", action, name, w.Code, w.Body, f.acts, f.sessions.closed)
			}
			if id != "" {
				refusals[action+" "+name] = strings.ReplaceAll(w.Body.String(), id, "ID")
			}
		}
		if a, b := refusals[action+" another run's"], refusals[action+" a missing"]; a != b || a != refusals[action+" another tool's"] {
			t.Errorf("%s: a run can tell another run's session from none:\n%s\n%s\n%s", action, a, b, refusals[action+" another tool's"])
		}
	}
}

func TestRunCallBrowserRefusals(t *testing.T) {
	session := `"session_id":"` + runBrowserSession + `"`
	cases := map[string]string{
		"no action":            `{"url":"https://example.com/"}`,
		"an unknown action":    `{"action":"teleport",` + session + `}`,
		"an unknown argument":  `{"action":"snapshot",` + session + `,"thread":"t"}`,
		"open without a url":   `{"action":"open"}`,
		"a screenshot":         `{"action":"snapshot",` + session + `,"screenshot":true}`,
		"a full-page capture":  `{"action":"snapshot",` + session + `,"full_page":false}`,
		"a pdf":                `{"action":"pdf",` + session + `}`,
		"a pdf argument":       `{"action":"snapshot",` + session + `,"pdf":{"landscape":true}}`,
		"a recording":          `{"action":"open","url":"https://example.com/","record":true}`,
		"extract, switched on": `{"action":"extract",` + session + `,"instruction":"the price"}`,
		"a form action":        `{"action":"check",` + session + `,"ref":1,"checked":true}`,
		"not an object":        `"open"`,
	}
	for name, args := range cases {
		f := newRunBrowserFixture()
		w := f.post(runBrowserBody(args))
		if w.Code != http.StatusBadRequest || problemCode(t, w) != api.CodeValidation || len(f.opens)+len(f.acts)+len(f.sessions.closed) != 0 {
			t.Errorf("%s: %d %s; opened %d, acted %v", name, w.Code, w.Body, len(f.opens), f.acts)
		}
	}

	// A session that ended is refused before an action is recorded.
	f := newRunBrowserFixture()
	f.sessions.threads[runBrowserSession] = agentstore.SandboxThread{State: "closed"}
	if w := f.post(runBrowserBody(`{"action":"snapshot",` + session + `}`)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "the session ended") || len(f.acts) != 0 {
		t.Fatalf("an ended session: %d %s", w.Code, w.Body)
	}
	// The admission's own refusal, such as a plan limit, is the answer.
	for _, args := range []string{`{"action":"open","url":"https://example.com/"}`, `{"action":"snapshot",` + session + `}`} {
		f = newRunBrowserFixture()
		f.refuse = api.ErrAgentLimit(api.PlanPro, "AgentRunToolSessionsMax", 2, 3)
		if w := f.post(runBrowserBody(args)); w.Code != f.refuse.Status || problemCode(t, w) != api.CodeAgentLimit || len(f.audits) != 0 {
			t.Fatalf("a plan limit on %s: %d %s", args, w.Code, w.Body)
		}
	}
	// A policy that lists only gregale_browse does not open a browser.
	f = newRunBrowserFixture()
	f.runs.policy.Tools[0].Name = "gregale_browse"
	if w := f.post(runBrowserBody(`{"action":"open","url":"https://example.com/"}`)); w.Code != http.StatusForbidden || len(f.opens) != 0 {
		t.Fatalf("a policy without the tool: %d %s", w.Code, w.Body)
	}
	// A control plane without browser sessions refuses with not_implemented,
	// which the gateway hands the agent instead of retrying.
	f = newRunBrowserFixture()
	f.h.RunBrowserOpen = nil
	if w := f.post(runBrowserBody(`{"action":"open","url":"https://example.com/"}`)); w.Code != http.StatusNotImplemented {
		t.Fatalf("without an opener: %d %s", w.Code, w.Body)
	}
}
