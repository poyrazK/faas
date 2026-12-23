package outbound

// adr: 20261222121500 amendment 1 — the gateway keeps a run's content only
// for a version that opted in: what each model call added and answered, and
// each tool call's arguments and result.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestNewModelMessages(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"anthropic first call": {`{"system":"rules","tools":[{"name":"x"}],"messages":[{"role":"user","content":"fix it"}]}`, "fix it"},
		"anthropic tool result": {`{"messages":[{"role":"user","content":"fix it"},{"role":"assistant","content":[{"type":"tool_use","name":"ls","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"a.go"},{"type":"image","source":{"data":"QUJD"}}]}]}]}`, "a.go\n[image]"},
		"prefilled answer": {`{"messages":[{"role":"user","content":"fix it"},{"role":"assistant","content":"{"}]}`, "fix it"},
		"chat": {`{"messages":[{"role":"system","content":"rules"},{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{}}]}]}`,
			"hi\n[image_url]"},
		"chat tool result": {`{"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[]},{"role":"tool","content":"42"}]}`, "42"},
		"responses text":   {`{"instructions":"rules","input":"hi"}`, "hi"},
		"responses items": {`{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"reasoning"},
			{"type":"function_call","name":"ls","arguments":"{}"},{"type":"function_call_output","output":"a.go"}]}`, "a.go"},
		"gemini": {`{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"ls"}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"ls","response":{"files":["a.go"]}}}]}]}`, `{"files":["a.go"]}`},
		"another shape": {`{"model":"x","file":"y"}`, ""},
		"not JSON":      {`--form`, ""},
	} {
		if got := newModelMessages([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestModelAnswer(t *testing.T) {
	const jsonType, sse = "application/json", "text/event-stream; charset=utf-8"
	for name, tc := range map[string]struct{ contentType, body, want string }{
		"anthropic": {jsonType, `{"content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"done"},{"type":"tool_use","name":"ls","input":{"p":"."}}]}`,
			"done\n[ls({\"p\":\".\"})]"},
		"anthropic stream": {sse, `event: x
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"let me "}}
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"look"}}
data: {"type":"content_block_start","content_block":{"type":"tool_use","name":"ls","input":{}}}
data: {"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{\"p\":"}}
data: {"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"1}"}}`, "let me look\n[ls({\"p\":1})]"},
		"responses": {jsonType, `{"output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]},{"type":"function_call","name":"ls","arguments":"{}"}]}`,
			"ok\n[ls({})]"},
		"responses stream": {sse, `data: {"type":"response.output_text.delta","delta":"ok"}
data: {"type":"response.output_item.done","item":{"type":"function_call","name":"ls","arguments":"{}"}}`, "ok\n[ls({})]"},
		"responses stream says it once": {sse, `data: {"type":"response.reasoning_summary_text.done","text":"hm"}
data: {"type":"response.output_text.delta","delta":"o"}
data: {"type":"response.output_text.delta","delta":"k"}
data: {"type":"response.output_text.done","text":"ok"}
data: {"type":"response.failed","response":{"instructions":"rules","error":{"code":"x"}}}`, "ok\n{\"error\":{\"code\":\"x\"}}"},
		"only reasoning": {jsonType, `{"error":null,"output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"hm"}]}]}`, ""},
		"unknown shape":  {jsonType, `{"analysis":"hm"}`, ""},
		"images":         {jsonType, `{"data":[{"b64_json":"QUJD"}]}`, "[1 images]"},
		"chat tool call": {jsonType, `{"choices":[{"message":{"content":null,"tool_calls":[{"function":{"name":"ls","arguments":"{\"p\":1}"}}]}}]}`, `[ls({"p":1})]`},
		"chat stream tool calls": {sse, `data: {"choices":[{"delta":{"content":"look"}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"ls","arguments":""}},{"index":1,"function":{"name":"cat","arguments":"{}"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"p\":1}"}}]}}]}`, "look\n[ls({\"p\":1})]\n[cat({})]"},
		"gemini": {jsonType, `{"candidates":[{"content":{"parts":[{"text":"hm","thought":true},{"text":"ok"},{"functionCall":{"name":"ls","args":{}}}]}}]}`, "ok\n[ls({})]"},
		"gemini stream": {sse, `data: {"candidates":[{"content":{"parts":[{"text":"hm","thought":true},{"text":"o"}]}}]}
data: {"candidates":[{"content":{"parts":[{"text":"k"},{"functionCall":{"name":"ls","args":{}}}]}}]}`, "ok\n[ls({})]"},
		"chat":           {jsonType, `{"choices":[{"message":{"content":"ok"}}]}`, "ok"},
		"chat stream":    {sse, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\ndata: [DONE]", "ok"},
		"provider error": {jsonType, `{"error":{"message":"overloaded"}}`, `{"error":{"message":"overloaded"}}`},
		"audio":          {"audio/mpeg", "ID3", ""},
	} {
		if got := modelAnswer([]byte(tc.body), tc.contentType, false); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A secret is found wherever a call or a message puts it: beside an escape,
// under a secret-named key, or split over stream events.
func TestModelTextIsRedacted(t *testing.T) {
	const jsonType, sse = "application/json", "text/event-stream"
	arguments := `{\"content\":\"x\\nPASSWORD=hunter2xyz\",\"dbPassword\":[\"hunter2xyz\"]}`
	for name, got := range map[string]string{
		"anthropic": modelAnswer([]byte(`{"content":[{"type":"tool_use","name":"Write","input":{"content":"x\nPASSWORD=hunter2xyz"}}]}`), jsonType, false),
		"anthropic stream": modelAnswer([]byte(`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Write"}}
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"content\":\"x\\nPASSWORD=hunt"}}
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"er2xyz\"}"}}`), sse, false),
		"responses": modelAnswer([]byte(`{"output":[{"type":"function_call","name":"Write","arguments":"`+arguments+`"}]}`), jsonType, false),
		"chat":      modelAnswer([]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"Write","arguments":"`+arguments+`"}}]}}]}`), jsonType, false),
		"cut call": modelAnswer([]byte(`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Write"}}
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"content\":\"x\\nPASSWORD=hunter2xyz\", \"b\": \"AKIAhunter2"}}`), sse, true),
		"tool result": newModelMessages([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"see"},{"type":"tool_result","content":"{\"a\":\"x\\nPASSWORD=hunter2xyz\"}"}]}]}`)),
	} {
		if strings.Contains(got, "hunter2") || !strings.Contains(got, "[REDACTED:secret_value]") {
			t.Errorf("%s: %q", name, got)
		}
	}
	image := []byte(`{"data":[{"b64_json":"` + strings.Repeat("QUJD", 100))
	if got := modelAnswer(image, jsonType, true); got != "" {
		t.Errorf("a cut response was kept raw: %q", got)
	}
}

func TestRunModelCapture(t *testing.T) {
	var none *runModelCapture
	if none.content() != (RunEventContent{}) {
		t.Error("a call without a capture has content")
	}
	c := newRunModelCapture(&aiRequest{body: []byte(`{"messages":[{"role":"user","content":"mail jo@example.com"}]}`)}, "text/event-stream")
	c.Write([]byte(`data: {"choices":[{"delta":{"content":"it is ok"}}]}` + "\n"))
	c.Write(make([]byte, api.AgentRunContentCaptureMaxBytes))
	got := c.content()
	if got.Input.Text != "mail [REDACTED:email]" || got.Output.Text != "it is" || !got.Output.Truncated || len(c.response) != api.AgentRunContentCaptureMaxBytes {
		t.Fatalf("content %+v, kept %d bytes", got, len(c.response))
	}
}

func TestCapabilityGatewayRecordsContent(t *testing.T) {
	store := &timelineStore{fakeApprovalStore: fakeApprovalStore{fakeCapabilityStore: fakeCapabilityStore{running: true,
		caps: AgentRunCapabilities{Policy: allow("web_fetch"), Plan: api.PlanPro, RecordContent: true}}}}
	cs := connect(t, serveCapabilities(t, store, &fakeTool{name: "web_fetch", enabled: true}))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{"url": "https://a", "api_key": "k"}})
	if err != nil || res.IsError {
		t.Fatalf("call %+v %v", res, err)
	}
	store.tmu.Lock()
	defer store.tmu.Unlock()
	if got := store.content[api.AgentRunEventToolStarted]; got.Input.Text != `{"api_key":"[REDACTED:secret_value]","url":"https://a"}` || got.Output.Text != "" {
		t.Errorf("started %+v", got)
	}
	if got := store.content[api.AgentRunEventToolFinished]; !strings.HasPrefix(got.Output.Text, "ran for ") || got.Input.Text != "" {
		t.Errorf("finished %+v", got)
	}
	for _, raw := range store.raw {
		if strings.Contains(raw, "https://a") || strings.Contains(raw, "ran for") {
			t.Errorf("event metadata holds content: %s", raw)
		}
	}
}

func TestPostgresRunContentIsOptIn(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	store := agents.New(pool)
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []bool{false, true} {
		account, lease := uuid.NewString(), uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, account); err != nil {
			t.Fatal(err)
		}
		agent, _, err := store.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
			PromptTemplate: "go", TimeoutSec: 300, RecordContent: record}, 10)
		if err != nil {
			t.Fatal(err)
		}
		run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api",
			Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if _, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
			t.Fatalf("claim %v %v", found, err)
		}
		if err := store.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
			t.Fatal(err)
		}
		caps, ok, err := a.AgentRunCapabilities(ctx, AgentRunIdentity{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1})
		if err != nil || !ok || caps.RecordContent != record {
			t.Fatalf("capabilities %+v %v %v", caps, ok, err)
		}
		// Even a writer that ignores the switch records nothing.
		if err := a.AppendRunEvent(ctx, account, run.ID, api.AgentRunEventModelCall, []byte(`{}`), RunEventContent{
			Input: agentcontent.Part{Text: "asked"}, Output: agentcontent.Part{Text: "answered", Truncated: true}}); err != nil {
			t.Fatal(err)
		}
		page, err := store.RunEvents(ctx, account, run.ID, 0, 100)
		if err != nil || len(page.Items) == 0 {
			t.Fatalf("%+v %v", page, err)
		}
		last := page.Items[len(page.Items)-1]
		content, err := store.RunEventContent(ctx, account, run.ID, last.Seq)
		if last.HasContent != record || (err == nil) != record {
			t.Fatalf("record_content=%v kept %+v %v", record, content, err)
		}
		if record && (*content.Input != "asked" || *content.Output != "answered" || content.InputTruncated || !content.OutputTruncated) {
			t.Fatalf("content %+v", content)
		}
	}
}
