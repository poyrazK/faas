package intake_test

// adr: 20261228150000 — each SDK's spans become the same few fields, nothing
// else is kept, and text only when the account asked for it.

import (
	"strings"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
)

var now = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func value(v any) *commonpb.AnyValue {
	switch v := v.(type) {
	case string:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}
	case int:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: int64(v)}}
	case float64:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v}}
	case []any:
		out := &commonpb.ArrayValue{}
		for _, item := range v {
			out.Values = append(out.Values, value(item))
		}
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: out}}
	case map[string]any:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: attrs(v)}}}
	}
	panic("unknown value")
}

func attrs(in map[string]any) []*commonpb.KeyValue {
	var out []*commonpb.KeyValue
	for k, v := range in {
		out = append(out, &commonpb.KeyValue{Key: k, Value: value(v)})
	}
	return out
}

func span(name string, a map[string]any) *tracepb.Span {
	return &tracepb.Span{TraceId: []byte("0123456789abcdef"), SpanId: []byte("01234567"), Name: name, Attributes: attrs(a),
		StartTimeUnixNano: uint64(now.UnixNano()), EndTimeUnixNano: uint64(now.Add(time.Second).UnixNano())}
}

func export(service string, spans ...*tracepb.Span) *coltracepb.ExportTraceServiceRequest {
	return &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: attrs(map[string]any{"service.name": service})},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}}}}}
}

func TestSDKs(t *testing.T) {
	for name, tc := range map[string]struct {
		attrs map[string]any
		want  intake.Span // the fields that differ from the zero value
		in    string
		out   string
	}{
		"GenAI chat": {map[string]any{"gen_ai.operation.name": "chat", "gen_ai.provider.name": "anthropic", "gen_ai.request.model": "a", "gen_ai.response.model": "claude-sonnet-5",
			"gen_ai.usage.input_tokens": 10, "gen_ai.usage.output_tokens": 5, "gen_ai.usage.cache_read.input_tokens": 3, "gen_ai.conversation.id": "c1",
			"gen_ai.input.messages": []any{map[string]any{"role": "user"}}, "gen_ai.output.messages": `[{"role":"assistant"}]`},
			intake.Span{Kind: "model", Provider: "anthropic", Model: "claude-sonnet-5", InputTokens: 10, OutputTokens: 5, CachedTokens: 3, Conversation: "c1"},
			`[{"role":"user"}]`, `[{"role":"assistant"}]`},
		"GenAI agent": {map[string]any{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "triage", "gen_ai.usage.input_tokens": 99, "gen_ai.request.model": "m"},
			intake.Span{Kind: "agent", Agent: "triage"}, "", ""},
		"GenAI tool": {map[string]any{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "search", "gen_ai.tool.call.arguments": "q", "gen_ai.tool.call.result": "r"},
			intake.Span{Kind: "tool", Tool: "search"}, "q", "r"},
		"OpenInference": {map[string]any{"openinference.span.kind": "LLM", "llm.model_name": "gpt", "llm.provider": "openai", "llm.token_count.prompt": 7, "llm.token_count.completion": 2.0,
			"llm.input_messages.1.message.content": "hello", "llm.input_messages.1.message.role": "user", "llm.input_messages.0.message.role": "system", "llm.input_messages.0.message.content": "be kind",
			"output.value": "hi"},
			intake.Span{Kind: "model", Provider: "openai", Model: "gpt", InputTokens: 7, OutputTokens: 2}, "system: be kind\n\nuser: hello", "hi"},
		"OpenInference chain": {map[string]any{"openinference.span.kind": "CHAIN", "llm.model_name": "gpt"}, intake.Span{Kind: "step"}, "", ""},
		"OpenLLMetry tool": {map[string]any{"traceloop.span.kind": "tool", "traceloop.entity.name": "db", "traceloop.entity.input": "x"},
			intake.Span{Kind: "tool", Tool: "db"}, "x", ""},
		"OpenLLMetry chat": {map[string]any{"gen_ai.system": "OpenAI", "gen_ai.request.model": "gpt", "gen_ai.usage.prompt_tokens": 4, "gen_ai.prompt.0.role": "user", "gen_ai.prompt.0.content": "q",
			"gen_ai.completion.0.content": "a", "gen_ai.completion.0.finish_reason": "stop"},
			intake.Span{Kind: "model", Provider: "OpenAI", Model: "gpt", InputTokens: 4}, "user: q", "a"},
		"Vercel outer call": {map[string]any{"ai.operationId": "ai.generateText", "ai.model.id": "gpt", "ai.usage.inputTokens": 50}, intake.Span{Kind: "step"}, "", ""},
		"Vercel model call": {map[string]any{"ai.operationId": "ai.generateText.doGenerate", "ai.model.id": "gpt", "ai.model.provider": "openai", "ai.usage.inputTokens": 50, "ai.usage.outputTokens": 1,
			"ai.prompt.messages": "p", "ai.response.text": "t"}, intake.Span{Kind: "model", Provider: "openai", Model: "gpt", InputTokens: 50, OutputTokens: 1}, "p", "t"},
		"Vercel tool":   {map[string]any{"ai.operationId": "ai.toolCall", "ai.toolCall.name": "weather", "ai.toolCall.args": "{}"}, intake.Span{Kind: "tool", Tool: "weather"}, "{}", ""},
		"anything else": {map[string]any{"http.route": "/x", "user.email": "jo@example.com"}, intake.Span{Kind: "step"}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, invalid := intake.Read(export("shop", span("step 1", tc.attrs)), true, now)
			if invalid != 0 || len(got) != 1 {
				t.Fatalf("%d spans, %d invalid", len(got), invalid)
			}
			s := got[0]
			if s.Input.Text != tc.in || s.Output.Text != tc.out {
				t.Errorf("text %q and %q", s.Input.Text, s.Output.Text)
			}
			want := tc.want
			want.TraceID, want.ID, want.Name, want.Service = "30313233343536373839616263646566", "3031323334353637", "step 1", "shop"
			want.Start, want.End, want.Input, want.Output = now, now.Add(time.Second), s.Input, s.Output
			if s != want {
				t.Errorf("got  %+v\nwant %+v", s, want)
			}
			got, _ = intake.Read(export("shop", span("step 1", tc.attrs)), false, now)
			if s := got[0]; s.Input.Text+s.Output.Text+s.Error != "" {
				t.Errorf("text kept without asking: %+v", s)
			}
		})
	}
}

func TestErrorsAndEvents(t *testing.T) {
	s := span("chat", map[string]any{"gen_ai.operation.name": "chat"})
	s.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "no reply for jo@example.com"}
	s.Events = []*tracepb.Span_Event{{Name: "exception", Attributes: attrs(map[string]any{"exception.type": "TimeoutError", "exception.message": "m"})},
		{Name: "gen_ai.content.prompt", Attributes: attrs(map[string]any{"gen_ai.prompt": "from an event"})}}
	got, _ := intake.Read(export("unknown_service:python", s), false, now)
	if g := got[0]; !g.Failed || g.ErrorType != "TimeoutError" || g.Error != "" || g.Input.Text != "" || g.Service != "" {
		t.Errorf("without content: %+v", g)
	}
	got, _ = intake.Read(export("x", s), true, now)
	if g := got[0]; g.Error != "no reply for [REDACTED:email]" || g.Input.Text != "from an event" {
		t.Errorf("with content: %+v", g)
	}
}

func TestLabelsAreRedactedAndBounded(t *testing.T) {
	s := span("mail jo@example.com\nnow "+strings.Repeat("é", 300), map[string]any{"gen_ai.agent.name": strings.Repeat("a", 300)})
	got, _ := intake.Read(export("x", s), false, now)
	if g := got[0]; !strings.HasPrefix(g.Name, "mail [REDACTED:email] now é") || len(g.Name) > 256 || len(g.Agent) != 256 {
		t.Errorf("name %q, agent of %d bytes", g.Name, len(g.Agent))
	}
}

func TestUnusableSpans(t *testing.T) {
	for name, change := range map[string]func(*tracepb.Span){
		"no trace ID":   func(s *tracepb.Span) { s.TraceId = nil },
		"zero trace ID": func(s *tracepb.Span) { s.TraceId = make([]byte, 16) },
		"short span ID": func(s *tracepb.Span) { s.SpanId = []byte("abc") },
		"no start":      func(s *tracepb.Span) { s.StartTimeUnixNano = 0 },
		"far future":    func(s *tracepb.Span) { s.EndTimeUnixNano = 1 << 63 },
		"next week":     func(s *tracepb.Span) { s.EndTimeUnixNano = uint64(now.Add(7 * 24 * time.Hour).UnixNano()) },
	} {
		s := span("x", nil)
		change(s)
		if got, invalid := intake.Read(export("x", s), true, now); len(got) != 0 || invalid != 1 {
			t.Errorf("%s: %d spans, %d invalid", name, len(got), invalid)
		}
	}
	// A clock that went back makes a step of no length.
	s := span("x", nil)
	s.EndTimeUnixNano = 1
	if got, _ := intake.Read(export("x", s), false, now); len(got) != 1 || !got[0].End.Equal(got[0].Start) {
		t.Errorf("%+v", got)
	}
}

func TestIDs(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	if got := intake.UUID(id); got != "4bf92f35-77b3-4da6-a3ce-929d0e0e4736" {
		t.Error(got)
	}
	for _, text := range []string{id, strings.ToUpper(id), intake.UUID(id)} {
		if got, ok := intake.ParseID(text); !ok || got != id {
			t.Errorf("%s: %s %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "xyz", id[1:], strings.Repeat("0", 32)} {
		if _, ok := intake.ParseID(text); ok {
			t.Errorf("%q accepted", text)
		}
	}
}
