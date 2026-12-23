package agentcontext_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

func kinds(segs []agentcontext.RawSegment) string {
	parts := make([]string, len(segs))
	for i, s := range segs {
		parts[i] = s.Kind
		if s.Role != "" {
			parts[i] += "/" + s.Role
		}
		if s.Name != "" {
			parts[i] += ":" + s.Name
		}
	}
	return strings.Join(parts, " ")
}

func TestSegmentRequestFormats(t *testing.T) {
	tests := []struct {
		name   string
		format agentcontext.Format
		body   string
		want   string
	}{
		{"anthropic", agentcontext.FormatAnthropic, `{
			"tools":[{"name":"grep","input_schema":{}}],
			"system":[{"type":"text","text":"be brief","cache_control":{"type":"ephemeral"}}],
			"messages":[
				{"role":"user","content":"find it"},
				{"role":"assistant","content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"t1","name":"grep","input":{}}]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"x.go:1"},{"type":"image","source":{}}]}]}`,
			"tool:grep system message/user message/assistant tool_result/user:grep image/user"},
		{"openai chat", agentcontext.FormatOpenAI, `{
			"tools":[{"type":"function","function":{"name":"lookup"}}],
			"messages":[
				{"role":"system","content":"rules"},
				{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"x"}}]},
				{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"c1","content":"42"}]}`,
			"tool:lookup system/system image/user message/user message/assistant tool_result/tool:lookup"},
		{"openai responses", agentcontext.FormatOpenAI, `{
			"instructions":"rules","tools":[{"type":"function","name":"lookup"}],
			"input":[{"role":"user","content":"hi"},
				{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"},
				{"type":"function_call_output","call_id":"c1","output":"42"}]}`,
			"tool:lookup system message/user message/assistant tool_result/tool:lookup"},
		{"gemini", agentcontext.FormatGemini, `{
			"systemInstruction":{"parts":[{"text":"rules"}]},
			"tools":[{"functionDeclarations":[{"name":"a"},{"name":"b"}]}],
			"contents":[{"role":"user","parts":[{"text":"hi"},{"inlineData":{"mimeType":"application/pdf","data":"x"}}]},
				{"role":"user","parts":[{"functionResponse":{"name":"a","response":{}}}]}]}`,
			"tool:a tool:b system document/user message/user tool_result/user:a"},
		{"converse", agentcontext.FormatConverse, `{
			"system":[{"text":"rules"},{"cachePoint":{"type":"default"}}],
			"toolConfig":{"tools":[{"toolSpec":{"name":"grep"}}]},
			"messages":[{"role":"assistant","content":[{"toolUse":{"toolUseId":"u1","name":"grep","input":{}}}]},
				{"role":"user","content":[{"toolResult":{"toolUseId":"u1","content":[]}},{"document":{}}]}]}`,
			"tool:grep system message/assistant tool_result/user:grep document/user"},
		{"unparsable", agentcontext.FormatAnthropic, `not json`, "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kinds(agentcontext.SegmentRequest(tt.format, []byte(tt.body))); got != tt.want {
				t.Fatalf("segments = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSegmentDigestIgnoresCacheMarkersAndKeyOrder(t *testing.T) {
	a := agentcontext.SegmentRequest(agentcontext.FormatAnthropic,
		[]byte(`{"system":[{"type":"text","text":"rules"}],"messages":[]}`))
	b := agentcontext.SegmentRequest(agentcontext.FormatAnthropic,
		[]byte(`{"system":[{"text":"rules","type":"text","cache_control":{"type":"ephemeral"}}],"messages":[]}`))
	if len(a) != 1 || len(b) != 1 || a[0].Sum != b[0].Sum {
		t.Fatalf("a cache marker or key order changed the digest: %v %v", a, b)
	}
	key1, key2 := []byte("account-one"), []byte("account-two")
	d1 := agentcontext.FinishSegments(a, agentcontext.Usage{}, key1)[0].Digest
	d2 := agentcontext.FinishSegments(a, agentcontext.Usage{}, key2)[0].Digest
	if d1 == d2 || len(d1) != 64 {
		t.Fatalf("digests must be keyed per account: %s %s", d1, d2)
	}
}

func TestFinishSegmentsScalesFoldsAndMarksCache(t *testing.T) {
	raw := []agentcontext.RawSegment{
		{Kind: api.AgentContextSegmentSystem, Bytes: 400},
		{Kind: api.AgentContextSegmentMessage, Bytes: 400},
		{Kind: api.AgentContextSegmentMessage, Bytes: 200},
	}
	out := agentcontext.FinishSegments(raw, agentcontext.Usage{Known: true, InputTokens: 500, CachedInputTokens: 200}, []byte("k"))
	var total int64
	for _, s := range out {
		total += s.Tokens
		if !s.Estimate {
			t.Fatalf("a share of several segments must be an estimate: %+v", s)
		}
	}
	if total != 500 || out[0].Tokens != 200 || out[2].Tokens != 100 {
		t.Fatalf("tokens = %+v, want shares of 500 summing exactly", out)
	}
	if !out[0].Cached || out[1].Cached || out[2].Cached {
		t.Fatalf("only the first 200 tokens are cached: %+v", out)
	}
	one := agentcontext.FinishSegments(raw[:1], agentcontext.Usage{Known: true, InputTokens: 90}, []byte("k"))
	if one[0].Estimate || one[0].Tokens != 90 {
		t.Fatalf("a single segment is the exact total: %+v", one)
	}
	many := make([]agentcontext.RawSegment, api.AgentContextTurnSegmentsMax+10)
	for i := range many {
		many[i] = agentcontext.RawSegment{Kind: api.AgentContextSegmentMessage, Bytes: 4}
	}
	folded := agentcontext.FinishSegments(many, agentcontext.Usage{}, []byte("k"))
	last := folded[len(folded)-1]
	if len(folded) != api.AgentContextTurnSegmentsMax || last.Kind != api.AgentContextSegmentOther || last.Folded != 11 || last.Bytes != 44 {
		t.Fatalf("fold = %d segments, last %+v", len(folded), last)
	}
}

func TestValidRunKey(t *testing.T) {
	for key, want := range map[string]bool{
		"session-42": true, "agent-run:6f1c": true, "a.b_c@d+e=f|g": true,
		"": false, "has/slash": false, "has space": false, "é": false,
		strings.Repeat("k", api.AgentContextRunKeyMaxLen):   true,
		strings.Repeat("k", api.AgentContextRunKeyMaxLen+1): false,
	} {
		if got := agentcontext.ValidRunKey(key); got != want {
			t.Errorf("ValidRunKey(%q) = %v, want %v", key, got, want)
		}
	}
	if got := agentcontext.HostedRunKey(api.AgentContextRunSourceAgentRun, "x"); got != "agent-run:x" {
		t.Fatal(got)
	}
	if got := agentcontext.HostedRunKey(api.AgentContextRunSourceExecution, "x"); got != fmt.Sprintf("run:%s", "x") {
		t.Fatal(got)
	}
}
