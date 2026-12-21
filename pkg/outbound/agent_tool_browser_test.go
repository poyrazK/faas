package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeActions answers "still running" for the first reads, then the end.
type fakeActions struct {
	mu    sync.Mutex
	live  int
	end   agenttools.ActionEnd
	err   error
	reads []string
}

func (f *fakeActions) RunSandboxAction(_ context.Context, run AgentRunIdentity, sandboxID string, seq int) (agenttools.ActionEnd, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, fmt.Sprintf("%s/%s/%d", run.RunID, sandboxID, seq))
	if f.err != nil {
		return agenttools.ActionEnd{}, false, f.err
	}
	if len(f.reads) <= f.live {
		return agenttools.ActionEnd{}, false, nil
	}
	return f.end, true, nil
}

func browserTool(admit *fakeAdmitter, actions *fakeActions) *AgentToolBrowser {
	return &AgentToolBrowser{On: true, Apid: admit, Actions: actions, Poll: time.Millisecond}
}

// adr: 20261027090016 amendment 4 — the gateway's gregale_browser asks
// apid to admit the run's action with the run's verified claims, waits for
// that action of that session and returns the page's snapshot.
func TestAgentToolBrowserReturnsTheSnapshot(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 4}}
	actions := &fakeActions{live: 2, end: agenttools.ActionEnd{SessionID: "sb-1", Kind: "click", Seq: 4, ExitCode: exit(0),
		Output: []byte(`{"url":"https://example.com/next","title":"Next","status":200,"elements":[{"ref":1,"role":"link"}],"text":"Hello"}`)}}
	args := json.RawMessage(`{"action":"click","session_id":"sb-1","ref":2}`)
	text, isError, err := browserTool(admit, actions).Call(context.Background(), browseTestRun, args)
	if err != nil || isError {
		t.Fatalf("call = %q, %v, %v", text, isError, err)
	}
	var result agenttools.BrowserResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "sb-1" || result.Action != "click" || result.Seq != 4 || result.URL != "https://example.com/next" ||
		result.Title != "Next" || result.Text != "Hello" || len(result.Elements) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if result.ResultURL != "" || result.ScreenshotURL != "" || result.PDFURL != "" {
		t.Fatalf("the result has a URL a run cannot read: %s", text)
	}
	if !reflect.DeepEqual(actions.reads, []string{"run-1/sb-1/4", "run-1/sb-1/4", "run-1/sb-1/4"}) {
		t.Fatalf("action reads = %v", actions.reads)
	}
	req := admit.got[0]
	wantRun := api.AgentRunToolCaller{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease, TenantID: "tenant-1",
		AgentID: "agent-1", AgentVersion: 3}
	if len(admit.got) != 1 || req.Tool != agenttools.NameBrowser || req.Run != wantRun || string(req.Arguments) != string(args) ||
		len(req.CallID) != 32 {
		t.Fatalf("request = %+v", req)
	}
	if strings.Contains(text, browseTestLease) {
		t.Fatal("the result carries the run's lease")
	}
}

// close answers at once: apid's result is the call's, and no action is read.
func TestAgentToolBrowserCloseAnswersAtOnce(t *testing.T) {
	closed := `{"action":"close","closed":true,"session_id":"sb-1"}`
	actions := &fakeActions{}
	text, isError, err := browserTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", Result: closed}}, actions).
		Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"close","session_id":"sb-1"}`))
	if err != nil || isError || text != closed || len(actions.reads) != 0 {
		t.Fatalf("call = %q, %v, %v after %d reads", text, isError, err, len(actions.reads))
	}
}

func TestAgentToolBrowserResultsTheAgentSees(t *testing.T) {
	late, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	admitted := api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 2}
	tests := []struct {
		name    string
		ctx     context.Context
		admit   *fakeAdmitter
		actions *fakeActions
		want    string
	}{
		{"apid refuses", context.Background(), &fakeAdmitter{problem: api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Validation failed", `gregale_browser: this run has no browser session "sb-9"; open one`)}, &fakeActions{},
			`gregale_browser: Validation failed: gregale_browser: this run has no browser session "sb-9"; open one`},
		{"the action failed", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: "click", Seq: 2, ExitCode: exit(1),
				Output: []byte("no element has ref 9\n")}}, `"error":"no element has ref 9"`},
		{"the session ended first", context.Background(), &fakeAdmitter{call: admitted},
			&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: "click", Seq: 2, OutcomeCode: "run_ended"}},
			`"error":"the session ended before the action finished (run_ended)"`},
		{"the call's time ran out", late, &fakeAdmitter{call: admitted}, &fakeActions{live: 1 << 30},
			`"session_id":"sb-1"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, isError, err := browserTool(tc.admit, tc.actions).Call(tc.ctx, browseTestRun, json.RawMessage(`{"action":"click","session_id":"sb-1","ref":9}`))
			if err != nil || !isError || !strings.Contains(text, tc.want) {
				t.Fatalf("call = %q, %v, %v; want an error result with %q", text, isError, err, tc.want)
			}
			if tc.admit.problem != nil && len(tc.actions.reads) != 0 {
				t.Fatal("a refused call read an action")
			}
		})
	}
}

func TestAgentToolBrowserFaults(t *testing.T) {
	down := errors.New("connection refused")
	admitted := api.AgentRunToolCall{SandboxID: "sb-2", ActionSeq: 1}
	for name, tool := range map[string]*AgentToolBrowser{
		"apid is unreachable":       browserTool(&fakeAdmitter{err: down}, &fakeActions{}),
		"the action read fails":     browserTool(&fakeAdmitter{call: admitted}, &fakeActions{err: down}),
		"the session is not theirs": browserTool(&fakeAdmitter{call: admitted}, &fakeActions{err: errors.New("the run has no action 1 on session sb-2")}),
	} {
		text, isError, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"open","url":"https://x.example/"}`))
		if err == nil || text != "" || isError {
			t.Errorf("%s: call = %q, %v, %v; want the gateway's fault", name, text, isError, err)
		}
		if err != nil && strings.Contains(err.Error(), browseTestLease) {
			t.Errorf("%s: the error carries the run's lease", name)
		}
	}
}

func TestAgentToolBrowserResultFitsTheCap(t *testing.T) {
	elements := make([]map[string]any, 400)
	for i := range elements {
		elements[i] = map[string]any{"ref": i + 1, "role": "link", "name": strings.Repeat("n", 2000)}
	}
	page, _ := json.Marshal(map[string]any{"url": "https://x.example/", "status": 200, "title": "Long",
		"text": strings.Repeat("é", api.AgentCapabilityResultMaxBytes), "elements": elements})
	tool := browserTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 1}},
		&fakeActions{end: agenttools.ActionEnd{SessionID: "sb-1", Kind: "navigate", Seq: 1, ExitCode: exit(0), Output: page}})
	text, isError, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"open","url":"https://x.example/"}`))
	if err != nil || isError || len(text) > api.AgentCapabilityResultMaxBytes {
		t.Fatalf("call = %d bytes, %v, %v; the cap is %d", len(text), isError, err, api.AgentCapabilityResultMaxBytes)
	}
	var result agenttools.BrowserResult
	if err := json.Unmarshal([]byte(text), &result); err != nil || result.Action != "open" || result.Title != "Long" ||
		!result.Truncated || !result.MoreElements || len(result.Elements) == 0 {
		t.Fatalf("result: action %q, title %q, truncated %v, %d elements (more %v), %v", result.Action, result.Title,
			result.Truncated, len(result.Elements), result.MoreElements, err)
	}
}

// The gateway declares nothing of its own for the tool: name, schema and
// description are the catalog's gateway declaration, which leaves out what
// a run cannot read.
func TestAgentToolBrowserIsTheCatalogs(t *testing.T) {
	tool := &AgentToolBrowser{}
	declared := agenttools.BrowserGateway()
	if tool.Name() != declared.Name || tool.Name() != api.AgentCapabilityBrowser ||
		!reflect.DeepEqual(tool.InputSchema(), declared.InputSchema) || tool.Description() != declared.GatewayDescription ||
		tool.Description() == "" || declared.Class != agenttools.ClassCall {
		t.Fatalf("the gateway's %s is not the catalog's", tool.Name())
	}
	if !slices.Contains(api.AgentCapabilityTools, tool.Name()) {
		t.Fatal("no policy can name the tool")
	}
	for _, word := range []string{"wake", "result_url", "credential", "pdf", "screenshot", "recording"} {
		if strings.Contains(tool.Description(), word) {
			t.Errorf("the gateway's description speaks of %q, which is the RAP door's", word)
		}
	}
	for name, off := range map[string]*AgentToolBrowser{"nil": nil, "switched off": {Apid: &fakeAdmitter{}, Actions: &fakeActions{}},
		"no apid": {On: true, Actions: &fakeActions{}}, "no store": {On: true, Apid: &fakeAdmitter{}}} {
		if off.Enabled() {
			t.Errorf("a tool with %s is listed", name)
		}
	}
	// The task's timer starts once the session runs, so the call also has
	// AgentCapabilitySessionStartSec for its admission, queue wait and boot.
	start := time.Duration(api.AgentCapabilitySessionStartSec) * time.Second
	for plan, want := range map[api.Plan]time.Duration{api.PlanFree: 0, api.PlanHobby: time.Minute + start,
		api.PlanPro: 2*time.Minute + start, api.PlanScale: 2*time.Minute + start} {
		if got := tool.CallTimeout(plan); got != want {
			t.Errorf("%s: timeout %v, want %v (SandboxTaskTimeoutSec + AgentCapabilitySessionStartSec)", plan, got, want)
		}
	}
}

// A quick action is read soon, and a slow one no more often than poll.
func TestAwaitAgentToolBacksOff(t *testing.T) {
	var at []time.Duration
	began := time.Now()
	got, err := awaitAgentTool(context.Background(), 40*time.Millisecond, func(context.Context) (int, bool, error) {
		at = append(at, time.Since(began))
		return 7, len(at) == 6, nil
	})
	if err != nil || got != 7 {
		t.Fatalf("await = %d, %v", got, err)
	}
	// Waits of 5, 10, 20, 40 and 40 ms: 115 ms in all.
	if first, last := at[1]-at[0], at[5]-at[4]; first >= last {
		t.Errorf("the first wait was %v and the last %v; a quick action waits as long as a slow one", first, last)
	}
	if total := at[5]; total < 115*time.Millisecond {
		t.Errorf("six reads took %v; a slow action is read more often than poll allows", total)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := awaitAgentTool(ctx, time.Hour, func(context.Context) (int, bool, error) { return 0, false, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait = %v", err)
	}
	if _, err := awaitAgentTool(ctx, time.Hour, func(context.Context) (int, bool, error) { return 0, false, errors.New("conn closed") }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a read that failed because the call ended = %v", err)
	}
}
