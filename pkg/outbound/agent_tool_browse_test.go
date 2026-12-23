package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

const browseTestLease = "66666666-6666-6666-6666-666666666666"

var browseTestRun = AgentRunIdentity{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease, TenantID: "tenant-1",
	AgentID: "agent-1", AgentVersion: 3}

type fakeAdmitter struct {
	mu      sync.Mutex
	got     []api.AgentRunToolCallRequest
	call    api.AgentRunToolCall
	problem *api.Problem
	err     error
}

func (f *fakeAdmitter) AdmitRunToolCall(_ context.Context, req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	return f.call, f.problem, f.err
}

// fakeTasks answers live for the first reads, then the end.
type fakeTasks struct {
	mu    sync.Mutex
	live  int
	end   agenttools.BrowseTaskEnd
	err   error
	reads []string
}

func (f *fakeTasks) RunSandboxTask(_ context.Context, run AgentRunIdentity, sandboxID string) (agenttools.BrowseTaskEnd, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, run.RunID+"/"+sandboxID)
	if f.err != nil {
		return agenttools.BrowseTaskEnd{}, false, f.err
	}
	if len(f.reads) <= f.live {
		return agenttools.BrowseTaskEnd{}, false, nil
	}
	return f.end, true, nil
}

func exit(code int) *int { return &code }

func browseTool(admit *fakeAdmitter, tasks *fakeTasks) *AgentToolBrowse {
	return &AgentToolBrowse{On: true, Apid: admit, Tasks: tasks, Poll: time.Millisecond}
}

// adr: 20261027090016 amendment 4 — the gateway's gregale_browse asks apid
// to admit the run's call with the run's verified claims, waits for the
// task's session to end and returns what the browser read.
func TestAgentToolBrowseReturnsThePage(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}}
	tasks := &fakeTasks{live: 2, end: agenttools.BrowseTaskEnd{SandboxID: "sb-1", URL: "https://example.com/", ExitCode: exit(0),
		Output: []byte(`{"url":"https://example.com/","final_url":"https://example.com/home","status":200,"title":"Example","text":"Hello"}`)}}
	text, isError, err := browseTool(admit, tasks).Call(context.Background(), browseTestRun, json.RawMessage(`{"url":"https://example.com/"}`))
	if err != nil || isError {
		t.Fatalf("call = %q, %v, %v", text, isError, err)
	}
	var result agenttools.BrowseResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	want := agenttools.BrowseResult{SandboxID: "sb-1", URL: "https://example.com/", FinalURL: "https://example.com/home", Status: 200,
		Title: "Example", Text: "Hello"}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("result = %+v, want %+v", result, want)
	}
	if len(tasks.reads) != 3 || tasks.reads[0] != "run-1/sb-1" {
		t.Fatalf("task reads = %v", tasks.reads)
	}
	if len(admit.got) != 1 {
		t.Fatalf("admissions = %d", len(admit.got))
	}
	req := admit.got[0]
	wantRun := api.AgentRunToolCaller{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease, TenantID: "tenant-1",
		AgentID: "agent-1", AgentVersion: 3}
	if req.Tool != agenttools.NameBrowse || req.Run != wantRun || string(req.Arguments) != `{"url":"https://example.com/"}` ||
		len(req.CallID) != 32 || len(req.CallID) > api.AgentRunToolCallIDMaxBytes {
		t.Fatalf("request = %+v", req)
	}
	if strings.Contains(text, browseTestLease) {
		t.Fatal("the result carries the run's lease")
	}
}

func TestAgentToolBrowseCallIDsAreUnique(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}}
	tool := browseTool(admit, &fakeTasks{end: agenttools.BrowseTaskEnd{ExitCode: exit(0), Output: []byte(`{}`)}})
	for range 2 {
		if _, _, err := tool.Call(context.Background(), browseTestRun, nil); err != nil {
			t.Fatal(err)
		}
	}
	if admit.got[0].CallID == admit.got[1].CallID {
		t.Fatal("two calls share a call ID, so the second would find the first's session")
	}
	if string(admit.got[0].Arguments) != `{}` {
		t.Fatalf("missing arguments were sent as %q", admit.got[0].Arguments)
	}
}

func TestAgentToolBrowseResultsTheAgentSees(t *testing.T) {
	late, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	// A cancelled run, or a closed connection, ends the call's request: the
	// call answers, and the gateway does not count it as failed.
	gone, stop := context.WithCancel(context.Background())
	stop()
	tests := []struct {
		name  string
		ctx   context.Context
		admit *fakeAdmitter
		tasks *fakeTasks
		want  string
	}{
		{"apid refuses", context.Background(), &fakeAdmitter{problem: api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied,
			"Tool denied", "the run's agent version does not allow gregale_browse")}, &fakeTasks{},
			"gregale_browse: Tool denied: the run's agent version does not allow gregale_browse"},
		{"the fetch failed", context.Background(), &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}},
			&fakeTasks{end: agenttools.BrowseTaskEnd{SandboxID: "sb-1", URL: "https://x.example/", ExitCode: exit(1),
				Output: []byte("net::ERR_NAME_NOT_RESOLVED\n")}}, `"error":"net::ERR_NAME_NOT_RESOLVED"`},
		{"the session ended first", context.Background(), &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}},
			&fakeTasks{end: agenttools.BrowseTaskEnd{SandboxID: "sb-1", OutcomeCode: "run_ended", OutcomeMessage: "the run ended"}},
			`"outcome":{"code":"run_ended","message":"the run ended"}`},
		{"the call's time ran out", late, &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}}, &fakeTasks{live: 1 << 30},
			"gregale_browse: the page did not finish loading in time"},
		{"the request went away while waiting", gone, &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}},
			&fakeTasks{live: 1 << 30}, "gregale_browse: the call was cancelled"},
		{"the request went away while admitting", gone, &fakeAdmitter{err: context.Canceled}, &fakeTasks{},
			"gregale_browse: the call was cancelled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, isError, err := browseTool(tc.admit, tc.tasks).Call(tc.ctx, browseTestRun, json.RawMessage(`{"url":"https://x.example/"}`))
			if err != nil || !isError || !strings.Contains(text, tc.want) {
				t.Fatalf("call = %q, %v, %v; want an error result with %q", text, isError, err, tc.want)
			}
			if tc.admit.problem != nil && len(tc.tasks.reads) != 0 {
				t.Fatal("a refused call read a task")
			}
		})
	}
}

func TestAgentToolBrowseFaults(t *testing.T) {
	down := errors.New("connection refused")
	for name, tool := range map[string]*AgentToolBrowse{
		"apid is unreachable":    browseTool(&fakeAdmitter{err: down}, &fakeTasks{}),
		"the task read fails":    browseTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}}, &fakeTasks{err: down}),
		"the task is not theirs": browseTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-2"}}, &fakeTasks{err: errors.New("the run admitted no task sb-2")}),
	} {
		text, isError, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"url":"https://x.example/"}`))
		if err == nil || text != "" || isError {
			t.Errorf("%s: call = %q, %v, %v; want the gateway's fault", name, text, isError, err)
		}
		if err != nil && strings.Contains(err.Error(), browseTestLease) {
			t.Errorf("%s: the error carries the run's lease", name)
		}
	}
}

func TestAgentToolBrowseResultFitsTheCap(t *testing.T) {
	page, _ := json.Marshal(map[string]any{"url": "https://x.example/", "status": 200, "title": "Long",
		"text": strings.Repeat("é", api.AgentCapabilityResultMaxBytes)})
	tool := browseTool(&fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}},
		&fakeTasks{end: agenttools.BrowseTaskEnd{SandboxID: "sb-1", URL: "https://x.example/", ExitCode: exit(0), Output: page}})
	text, isError, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"url":"https://x.example/"}`))
	if err != nil || isError || len(text) > api.AgentCapabilityResultMaxBytes {
		t.Fatalf("call = %d bytes, %v, %v; the cap is %d", len(text), isError, err, api.AgentCapabilityResultMaxBytes)
	}
	var result agenttools.BrowseResult
	if err := json.Unmarshal([]byte(text), &result); err != nil || !result.Truncated || result.Title != "Long" ||
		len(result.Text) < api.AgentCapabilityResultMaxBytes/2 {
		t.Fatalf("result: truncated %v, title %q, %d bytes of text, %v", result.Truncated, result.Title, len(result.Text), err)
	}
}

// The gateway declares nothing of its own for the tool: name, schema and
// description are the catalog's, and a policy can name it.
func TestAgentToolBrowseIsTheCatalogs(t *testing.T) {
	tool := &AgentToolBrowse{}
	declared := agenttools.Browse()
	if tool.Name() != declared.Name || tool.Name() != api.AgentCapabilityBrowse ||
		!reflect.DeepEqual(tool.InputSchema(), declared.InputSchema) || tool.Description() != declared.GatewayDescription ||
		tool.Description() == "" || declared.Class != agenttools.ClassCall {
		t.Fatalf("the gateway's %s is not the catalog's", tool.Name())
	}
	if !strings.Contains(strings.Join(api.AgentCapabilityTools, ","), tool.Name()) {
		t.Fatal("no policy can name the tool")
	}
	for _, word := range []string{"wake", "result_url", "credential"} {
		if strings.Contains(tool.Description(), word) {
			t.Errorf("the gateway's description speaks of %q, which is the RAP door's", word)
		}
	}
	for name, off := range map[string]*AgentToolBrowse{"nil": nil, "switched off": {Apid: &fakeAdmitter{}, Tasks: &fakeTasks{}},
		"no apid": {On: true, Tasks: &fakeTasks{}}, "no store": {On: true, Apid: &fakeAdmitter{}}} {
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

// Through the gateway: listed only when on and allowed, counted against the
// run's budget, labelled agent_tools, and bounded by the tool's own timeout.
func TestCapabilityGatewayRunsACatalogTool(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1"}}
	tasks := &fakeTasks{end: agenttools.BrowseTaskEnd{SandboxID: "sb-1", URL: "https://example.com", ExitCode: exit(0),
		Output: []byte(`{"status":200,"title":"Example","text":"Hello"}`)}}
	browse := browseTool(admit, tasks)
	off := &AgentToolBrowse{Apid: admit, Tasks: tasks}
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Plan: api.PlanPro, Policy: allow(agenttools.NameBrowse)}}

	if got := listed(t, connect(t, serveCapabilities(t, store, off))); len(got) != 0 {
		t.Fatalf("switched off, the gateway lists %v", got)
	}
	cs := connect(t, serveCapabilities(t, store, &fakeTool{name: "web_fetch", enabled: true}, browse))
	if got := listed(t, cs); !reflect.DeepEqual(got, []string{agenttools.NameBrowse}) {
		t.Fatalf("listed = %v", got)
	}
	text, isError := callText(t, cs, agenttools.NameBrowse)
	if isError || !strings.Contains(text, `"title":"Example"`) {
		t.Fatalf("call = %q, %v", text, isError)
	}
	if store.calls != 1 || len(store.budgets) != 1 || store.budgets[0] != api.AgentToolCallsPerRunMax[api.PlanPro.PlanIndex()] {
		t.Fatalf("budget: %d calls reserved against %v", store.calls, store.budgets)
	}
	if got := admit.got[0].Run.RunID; got != capabilityTestRun.RunID {
		t.Fatalf("admitted for run %q", got)
	}

	start := time.Duration(api.AgentCapabilitySessionStartSec) * time.Second
	g := &CapabilityGateway{Tools: []CapabilityTool{browse, &fakeTool{name: "web_fetch", enabled: true}}}
	if got := g.callTimeout(browse, api.PlanPro); got != 2*time.Minute+start {
		t.Errorf("a catalog tool's timeout = %v", got)
	}
	if got := g.callTimeout(g.Tools[1], api.PlanPro); got != time.Minute {
		t.Errorf("a built-in tool's timeout = %v", got)
	}
	if got := g.callTimeout(browse, api.PlanFree); got != time.Minute {
		t.Errorf("a plan without the tool keeps the gateway's timeout, got %v", got)
	}
	caps := AgentRunCapabilities{Plan: api.PlanPro, Policy: allow(agenttools.NameBrowse)}
	if got := g.longestCall(caps); got != 3*time.Minute+start {
		t.Errorf("the relay's write deadline for a two-minute tool = %v", got)
	}
	if got := g.longestCall(AgentRunCapabilities{Plan: api.PlanPro, Policy: allow("web_fetch")}); got != 0 {
		t.Errorf("a run with built-in tools only moves the relay's deadline by %v", got)
	}
	source := func(name string) string { return capabilitySource(g.named(nil, name)) }
	if source(agenttools.NameBrowse) != capabilitySourceAgentTools || source("web_fetch") != capabilitySourceBuiltin ||
		source("unknown") != capabilitySourceBuiltin {
		t.Error("the metric sources are wrong")
	}
}

func TestCapabilityMetricsLabelCatalogTools(t *testing.T) {
	metrics, err := NewCapabilityMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	metrics.observe(capabilitySourceAgentTools, CapabilityAllowed, time.Now())
	metrics.observe(capabilitySourceBuiltin, CapabilityDenied, time.Now())
	if got := testutil.ToFloat64(metrics.calls.WithLabelValues("agent_tools", CapabilityAllowed)); got != 1 {
		t.Fatalf("outbound_capability_calls_total{source=agent_tools,decision=allowed} = %v", got)
	}
	if got := testutil.ToFloat64(metrics.calls.WithLabelValues("builtin", CapabilityDenied)); got != 1 {
		t.Fatalf("outbound_capability_calls_total{source=builtin,decision=denied} = %v", got)
	}
}
