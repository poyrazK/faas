package agenttrace_test

// adr: 20261222121500 — amendment 2: a run's timeline reads as one trace.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/onebox-faas/faas/pkg/agenttrace"
	"github.com/onebox-faas/faas/pkg/api"
)

const runID = "7f9c2ba4-0000-4000-8000-000000000001"

var at = time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

func event(seq int64, after time.Duration, kind, data string) api.AgentRunEvent {
	return api.AgentRunEvent{Seq: seq, Type: kind, At: at.Add(after), Data: json.RawMessage(data)}
}

func failedRun() (api.AgentRun, []api.AgentRunEvent) {
	started, finished := at, at.Add(20*time.Second)
	return api.AgentRun{ID: runID, Agent: "triage", AgentVersion: 3, State: "failed", QueuedAt: at.Add(-time.Second), StartedAt: &started, FinishedAt: &finished,
			Outcome: &api.AgentRunOutcome{Code: "harness_failed"}}, []api.AgentRunEvent{
			event(1, 0, api.AgentRunEventState, `{"state":"running"}`),
			event(2, 2*time.Second, api.AgentRunEventModelCall, `{"provider":"anthropic","model":"claude","outcome":"known","input_tokens":10,"duration_ms":1000,"tool_calls":[{"id":"t1","name":"Bash"},{"id":"t2","name":"Edit"},{"id":"t3","name":"Read"}]}`),
			event(3, 3*time.Second, api.AgentRunEventToolStarted, `{"call_id":"c1","tool":"web_fetch"}`),
			event(4, 4*time.Second, api.AgentRunEventToolFinished, `{"call_id":"c1","tool":"web_fetch","status":"ok"}`),
			event(5, 5*time.Second, api.AgentRunEventApprovalRequested, `{"approval_id":"a1","tool":"merge"}`),
			event(6, 8*time.Second, api.AgentRunEventApprovalClosed, `{"approval_id":"a1","tool":"merge","outcome":"denied"}`),
			event(7, 9*time.Second, api.AgentRunEventToolRefused, `{"tool":"merge","reason":"denied"}`),
			event(8, 12*time.Second, api.AgentRunEventModelCall, `{"model":"claude","outcome":"error","duration_ms":2000,"tool_results":[{"id":"t1"},{"id":"t2","error":true}]}`),
			event(9, 14*time.Second, api.AgentRunEventModelCall, `{"model":"claude","outcome":"known","duration_ms":1000,"tool_results":[{"id":"t1"},{"id":"t2","error":true}]}`),
			event(10, 15*time.Second, api.AgentRunEventToolStarted, `{"call_id":"c2","tool":"web_fetch"}`),
		}
}

func TestBuild(t *testing.T) {
	spans := agenttrace.Build(failedRun())
	type step struct {
		parent string
		from   time.Duration
		took   time.Duration
		failed bool
	}
	names := map[string]string{"": "none"}
	got := map[string]step{}
	for _, s := range spans {
		names[s.ID] = s.Name
	}
	if len(names) != len(spans)+1 {
		t.Fatalf("%d spans share IDs", len(spans)+1-len(names))
	}
	calls := 0
	for _, s := range spans {
		if s.TraceID != "7f9c2ba4000040008000000000000001" {
			t.Errorf("%s is in trace %q", s.Name, s.TraceID)
		}
		if s.Name == "chat claude" {
			calls++
			continue
		}
		if _, twice := got[s.Name+"/"+names[s.ParentID]]; twice {
			t.Errorf("%s is there twice", s.Name)
		}
		got[s.Name+"/"+names[s.ParentID]] = step{names[s.ParentID], s.Start.Sub(at), s.End.Sub(s.Start), s.Failed}
	}
	want := map[string]step{
		"invoke_agent triage/none": {"none", 0, 20 * time.Second, true},
		// The retried call repeats the results; the tools count once.
		"execute_tool Bash/chat claude":              {"chat claude", 2 * time.Second, 8 * time.Second, false},
		"execute_tool Edit/chat claude":              {"chat claude", 2 * time.Second, 8 * time.Second, true},
		"execute_tool web_fetch/invoke_agent triage": {"invoke_agent triage", 3 * time.Second, time.Second, false},
		"approval merge/invoke_agent triage":         {"invoke_agent triage", 5 * time.Second, 3 * time.Second, false},
		"execute_tool merge/invoke_agent triage":     {"invoke_agent triage", 9 * time.Second, 0, true},
	}
	if calls != 3 {
		t.Errorf("%d model calls, want 3", calls)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %+v, want %+v", name, got[name], w)
		}
	}
	// Read never sent a result back and c2 never ended.
	if len(got) != len(want) {
		t.Errorf("spans %+v", got)
	}
}

func TestBuildNeedsARunID(t *testing.T) {
	if spans := agenttrace.Build(api.AgentRun{ID: "run-1"}, nil); spans != nil {
		t.Errorf("an ID that is no trace ID gave %d spans", len(spans))
	}
}

// A collector accepts the export: OTLP's own schema reads it, and the IDs are
// hex of the right length.
func TestOTLP(t *testing.T) {
	spans := agenttrace.Build(failedRun())
	raw, err := agenttrace.OTLP("triage", spans)
	if err != nil {
		t.Fatal(err)
	}
	var schema coltrace.ExportTraceServiceRequest
	if err := protojson.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("not an OTLP request: %v", err)
	}
	if got := schema.ResourceSpans[0].ScopeSpans[0].Spans; len(got) != len(spans) || got[0].StartTimeUnixNano != uint64(at.UnixNano()) || got[0].Status.Message != "harness_failed" {
		t.Errorf("read back %d spans of %d: %v", len(got), len(spans), got[0])
	}
	for _, s := range spans {
		if len(s.TraceID) != 32 || len(s.ID) != 16 {
			t.Errorf("%s has IDs %q and %q", s.Name, s.TraceID, s.ID)
		}
	}
}

func TestBuildWithContent(t *testing.T) {
	run, events := failedRun()
	attrs := func(spans []agenttrace.Span) map[string]any {
		out := map[string]any{}
		for _, s := range spans {
			for _, a := range s.Attrs {
				out[a.Key] = a.Value
			}
		}
		return out
	}
	got := attrs(agenttrace.BuildWithContent(run, events, map[int64]agenttrace.Content{2: {Input: `say "hi"`, Output: "hi"}, 4: {Input: "{}", Output: "page"}}))
	for key, want := range map[string]string{
		"gen_ai.input.messages":      `[{"role":"user","parts":[{"type":"text","content":"say \"hi\""}]}]`,
		"gen_ai.output.messages":     `[{"role":"assistant","parts":[{"type":"text","content":"hi"}]}]`,
		"gen_ai.tool.call.arguments": "{}", "gen_ai.tool.call.result": "page",
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %s", key, got[key], want)
		}
		if _, ok := attrs(agenttrace.Build(run, events))[key]; ok {
			t.Errorf("%s is there without content", key)
		}
	}
}

// adr: 20261222121500 — amendments 5 and 6: the root says which loop the run
// was in and links the request that started it.
func TestRootLoopAndCaller(t *testing.T) {
	run, events := failedRun()
	run.Caller = &api.AgentRunCaller{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7"}
	events = append(events, event(11, 16*time.Second, api.AgentRunEventLoopDetected, `{"tool":"Bash","repeats":6}`),
		event(12, 17*time.Second, api.AgentRunEventLoopDetected, `{"tool":"Edit","repeats":9}`))
	spans := agenttrace.Build(run, events)
	attrs := map[string]any{}
	for _, a := range spans[0].Attrs {
		attrs[a.Key] = a.Value
	}
	if attrs["gregale.agent_run.loop.tool"] != "Bash" || attrs["gregale.agent_run.loop.repeats"] != int64(6) {
		t.Errorf("root attributes %v", attrs)
	}
	raw, err := agenttrace.OTLP("triage", spans)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"links":[{"traceId":"4bf92f3577b34da6a3ce929d0e0e4736","spanId":"00f067aa0ba902b7"}]`; strings.Count(string(raw), want) != 1 {
		t.Errorf("the export must link the caller once:\n%s", raw)
	}
	var called agenttrace.Span
	for _, s := range spans {
		if s.ID == agenttrace.CallSpanID(run.ID, "c1") {
			called = s
		}
	}
	if called.Name != "execute_tool web_fetch" {
		t.Errorf("the span ID a tool call sends is not the one of its step: %+v", called)
	}
}

// adr: 20261222121500 — amendment 11: a refused model call is a failed step.
func TestRefusedModelCall(t *testing.T) {
	run, events := failedRun()
	before := len(agenttrace.Build(run, events))
	spans := agenttrace.Build(run, append(events, event(11, 16*time.Second, api.AgentRunEventModelCallRefused, `{"provider":"openai","model":"gpt-5","reason":"daily_cost_limit"}`)))
	i := slices.IndexFunc(spans, func(s agenttrace.Span) bool { return s.Message == "refused: daily_cost_limit" })
	if len(spans) != before+1 || i < 0 || !spans[i].Failed || spans[i].Name != "chat gpt-5" {
		t.Errorf("spans %+v", spans)
	}
}
