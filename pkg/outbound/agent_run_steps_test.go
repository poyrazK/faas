package outbound

// adr: 20261222121500 — amendment 2: a run's model calls name the tools its
// harness ran and link each result to its call, without what either holds.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRunRequestSteps(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []runToolResult
		noThread   bool
	}{
		{"anthropic", `{"messages":[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"tool_use","id":"old"}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"old","content":"x"}]},{"role":"assistant","content":[]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"SECRET"},{"type":"tool_result","tool_use_id":"b","is_error":true}]}]}`,
			[]runToolResult{{ID: "a"}, {ID: "b", Error: true}}, false},
		{"chat", `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"go"},{"role":"assistant","tool_calls":[]},
			{"role":"tool","tool_call_id":"a","content":"SECRET"},{"role":"tool","tool_call_id":"b","content":"x"}]}`, []runToolResult{{ID: "a"}, {ID: "b"}}, false},
		{"responses", `{"input":[{"role":"user","content":[{"type":"input_text","text":"go"}]},{"type":"function_call","call_id":"a"},
			{"type":"function_call_output","call_id":"a","output":"SECRET"}]}`, []runToolResult{{ID: "a"}}, false},
		{"bedrock", `{"messages":[{"role":"user","content":[{"text":"go"}]},{"role":"assistant","content":[]},
			{"role":"user","content":[{"toolResult":{"toolUseId":"a","status":"error"}}]}]}`, []runToolResult{{ID: "a", Error: true}}, false},
		{"gemini", `{"contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[]},
			{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f"}},{"functionResponse":{"name":"g"}}]}]}`, []runToolResult{{ID: "a"}}, false},
		{"first call", `{"messages":[{"role":"user","content":"go"}]}`, nil, false},
		{"plain prompt", `{"input":"go"}`, nil, true},
		{"another shape", `{"messages":"go"}`, nil, true},
		{"not JSON", `go`, nil, true},
		{"no body", ``, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread, got := runRequestSteps("run-1", []byte(tc.body))
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Errorf("results %+v, want %+v", got, tc.want)
			}
			if (thread == "") != tc.noThread {
				t.Errorf("thread %q", thread)
			}
		})
	}
}

// A conversation keeps its thread as it grows and as the harness moves its
// cache marker; another conversation, and the same one in another run, differ.
func TestRunThread(t *testing.T) {
	thread := func(run, body string) string { label, _ := runRequestSteps(run, []byte(body)); return label }
	first := thread("run-1", `{"messages":[{"role":"user","content":[{"type":"text","text":"go","cache_control":{"type":"ephemeral"}}]}]}`)
	later := thread("run-1", `{"messages":[{"role":"user","content":[{"type":"text","text":"go"}]},{"role":"assistant","content":"ok"},{"role":"user","content":"more"}]}`)
	if first == "" || first != later {
		t.Errorf("one conversation has threads %q and %q", first, later)
	}
	if other := thread("run-1", `{"messages":[{"role":"user","content":"search"}]}`); other == first {
		t.Error("a subagent's conversation has its parent's thread")
	}
	if other := thread("run-2", `{"messages":[{"role":"user","content":"go"}]}`); other == first {
		t.Error("the thread is the same in another run, so it tells about the prompt")
	}
}

// The IDs of an answer's tool calls are kept in every format, streamed or not.
func TestRunToolCallIDs(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, body string
		format                  aiWireFormat
	}{
		{"anthropic", "application/json", `{"content":[{"type":"tool_use","id":"id-1","name":"Bash","input":{}}]}`, aiFormatAnthropic},
		{"anthropic stream", "text/event-stream", "data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"id-1\",\"name\":\"Bash\"}}\n\n", aiFormatAnthropic},
		{"chat", "application/json", `{"choices":[{"message":{"tool_calls":[{"id":"id-1","function":{"name":"Bash","arguments":"{}"}}]}}]}`, aiFormatOpenAI},
		{"chat stream", "text/event-stream", "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"id-1\",\"function\":{\"name\":\"Bash\",\"arguments\":\"\"}}]}}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{}\"}}]}}]}\n\n", aiFormatOpenAI},
		{"responses", "application/json", `{"output":[{"type":"function_call","id":"fc","call_id":"id-1","name":"Bash","arguments":"{}"}]}`, aiFormatOpenAI},
		{"gemini", "application/json", `{"candidates":[{"content":{"parts":[{"functionCall":{"id":"id-1","name":"Bash","args":{}}}]}}]}`, aiFormatGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newAIUsageObserverFormat(tc.format, tc.contentType, time.Now)
			_, _ = o.Write([]byte(tc.body))
			o.Finish()
			if got, want := runToolCalls(&o.tools), []runToolCall{{ID: "id-1", Name: "Bash"}}; !reflect.DeepEqual(got, want) {
				t.Errorf("calls %+v, want %+v", got, want)
			}
		})
	}
}

// The largest event fits the table's 4 KiB check, whatever a provider or a
// harness names its calls.
func TestModelCallEventFits(t *testing.T) {
	long := strings.Repeat("\"", 500)
	event := modelCallEvent{Provider: "anthropic", Model: strings.Repeat("m", runEventModelMax), Outcome: "known", InputTokens: 1 << 40, OutputTokens: 1 << 40,
		CostMillicents: 1 << 40, DurationMillis: 1 << 40, FirstByteMillis: 1 << 40, CachedInputTokens: 1 << 40, Cached: true, Thread: "01234567",
		Loop: &modelCallLoop{Repeats: api.AgentRunLoopLimitMax, Calls: api.AgentRunLoopCallsMax}}
	var tools aiToolCalls
	items := []string{}
	for i := range api.OutboundAIToolCallsPerResponseMax + 5 {
		id := string(rune('a'+i)) + strings.Repeat("i", 500)
		tools.complete(id, strings.Repeat("<", 500), nil)
		tools.identify(id, id)
		items = append(items, `{"role":"user","content":[{"type":"tool_result","is_error":true,"tool_use_id":"`+id+`"}]}`)
	}
	event.ToolCalls = runToolCalls(&tools)
	_, event.ToolResults = runRequestSteps("run", []byte(`{"messages":[`+strings.Join(items, ",")+`]}`))
	raw, err := json.Marshal(event)
	if err != nil || len(event.ToolCalls) != api.OutboundAIToolCallsPerResponseMax || len(event.ToolResults) != api.OutboundAIToolCallsPerResponseMax {
		t.Fatalf("%d calls, %d results, %v", len(event.ToolCalls), len(event.ToolResults), err)
	}
	// jsonb's text form adds a space after each colon and comma.
	if size := len(raw) + strings.Count(string(raw), ":") + strings.Count(string(raw), ","); size > 4096 {
		t.Errorf("event has %d bytes", size)
	}
	if id := sanitizeAIToolCallID(long); len(id) > runToolCallIDMaxBytes || strings.Contains(id, `"`) {
		t.Errorf("ID %q would grow when encoded", id)
	}
}
