// Package intake reads OpenTelemetry traces of agents that run outside Gregale
// (ADR-20261228150000). It knows the attribute names of the OpenTelemetry
// GenAI conventions, OpenInference, OpenLLMetry and the Vercel AI SDK, and
// keeps a fixed set of fields. Every other attribute is dropped, because it
// may hold anything, and text is read only when the account records content.
package intake

import (
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// What a span was.
const (
	KindAgent = "agent"
	KindModel = "model"
	KindTool  = "tool"
	KindStep  = "step"
)

// labelMax bounds a kept name, in bytes. The CHECKs of agent_trace_spans hold
// the same value.
const labelMax = 256

// Span is one step of an outside trace. TraceID and ID are lowercase hex.
type Span struct {
	TraceID, ID, ParentID               string
	Name, Kind, Agent, Service          string
	Provider, Model, Tool, Conversation string
	Failed                              bool
	ErrorType                           string
	Start, End                          time.Time
	InputTokens                         int64
	OutputTokens                        int64
	CachedTokens                        int64
	// Input, Output and Error are redacted, and empty unless content is read.
	Input, Output agentcontent.Part
	Error         string
}

// Read returns an export's spans, and how many had no usable ID or time.
// content says whether to read what the spans read and wrote.
func Read(req *coltracepb.ExportTraceServiceRequest, content bool, now time.Time) (spans []Span, invalid int) {
	for _, rs := range req.GetResourceSpans() {
		service := attributes(rs.GetResource().GetAttributes()).text("service.name")
		if strings.HasPrefix(service, "unknown_service") {
			service = "" // what an SDK sends when nobody named the service
		}
		service = label(service)
		for _, ss := range rs.GetScopeSpans() {
			for _, in := range ss.GetSpans() {
				s, ok := read(in, content, now)
				if !ok {
					invalid++
					continue
				}
				s.Service = service
				spans = append(spans, s)
			}
		}
	}
	return spans, invalid
}

func read(in *tracepb.Span, content bool, now time.Time) (Span, bool) {
	s := Span{TraceID: id(in.GetTraceId(), 16), ID: id(in.GetSpanId(), 8), ParentID: id(in.GetParentSpanId(), 8)}
	start, end := in.GetStartTimeUnixNano(), in.GetEndTimeUnixNano()
	if s.TraceID == "" || s.ID == "" || start == 0 || start > math.MaxInt64 || end > math.MaxInt64 {
		return s, false
	}
	s.Start, s.End = time.Unix(0, int64(start)).UTC(), time.Unix(0, int64(max(start, end))).UTC()
	if s.End.After(now.Add(24 * time.Hour)) {
		return s, false
	}
	a := attributes(in.GetAttributes())
	s.Kind = kind(a)
	s.Name = label(in.GetName())
	s.Agent = label(a.text("gen_ai.agent.name", "agent.name"))
	s.Conversation = label(a.text("gen_ai.conversation.id", "session.id"))
	s.Failed = in.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR
	switch s.Kind {
	case KindModel:
		s.Provider = label(a.text("gen_ai.provider.name", "gen_ai.system", "llm.provider", "ai.model.provider"))
		s.Model = label(a.text("gen_ai.response.model", "gen_ai.request.model", "llm.model_name", "embedding.model_name", "ai.model.id"))
		// Only model calls count tokens: an agent's span repeats their sum.
		s.InputTokens = a.count("gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens", "llm.token_count.prompt", "ai.usage.inputTokens", "ai.usage.promptTokens")
		s.OutputTokens = a.count("gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens", "llm.token_count.completion", "ai.usage.outputTokens", "ai.usage.completionTokens")
		s.CachedTokens = a.count("gen_ai.usage.cache_read.input_tokens", "gen_ai.usage.cache_read_input_tokens", "llm.token_count.prompt_details.cache_read", "ai.usage.cachedInputTokens")
	case KindTool:
		s.Tool = label(a.text("gen_ai.tool.name", "tool.name", "ai.toolCall.name", "traceloop.entity.name"))
	}
	if s.Failed {
		s.ErrorType = label(a.text("error.type"))
	}
	for _, e := range in.GetEvents() {
		event := attributes(e.GetAttributes())
		if s.Failed && s.ErrorType == "" {
			s.ErrorType = label(event.text("exception.type"))
		}
		if content {
			// Some SDKs put a call's messages in an event of the span.
			for key, value := range event {
				if _, taken := a[key]; !taken {
					a[key] = value
				}
			}
		}
	}
	if content {
		s.Input = agentcontent.Text(a.content(inputs))
		s.Output = agentcontent.Text(a.content(outputs))
		if s.Failed {
			message := in.GetStatus().GetMessage()
			if message == "" {
				message = a.text("exception.message")
			}
			s.Error = agentcontent.Text(message).Text
		}
	}
	return s, true
}

// kind says what a span was. The Vercel AI SDK's outer spans carry a model's
// name and tokens too, so its own operation name is asked first.
func kind(a attrs) string {
	switch op := a.text("ai.operationId"); {
	case strings.HasSuffix(op, ".doGenerate"), strings.HasSuffix(op, ".doStream"), strings.HasSuffix(op, ".doEmbed"):
		return KindModel
	case op == "ai.toolCall":
		return KindTool
	case op != "":
		return KindStep
	}
	switch a.text("gen_ai.operation.name") {
	case "chat", "text_completion", "generate_content", "embeddings":
		return KindModel
	case "execute_tool":
		return KindTool
	case "invoke_agent", "create_agent", "invoke_workflow":
		return KindAgent
	}
	switch strings.ToUpper(a.text("openinference.span.kind", "traceloop.span.kind")) {
	case "LLM", "EMBEDDING":
		return KindModel
	case "TOOL":
		return KindTool
	case "AGENT", "WORKFLOW":
		return KindAgent
	case "":
	default:
		return KindStep
	}
	switch {
	case a.text("gen_ai.request.model", "gen_ai.response.model", "llm.model_name") != "":
		return KindModel
	case a.text("gen_ai.tool.name") != "":
		return KindTool
	}
	return KindStep
}

// Where a span's text is. A name that ends in a dot stands for the numbered
// attributes under it, as in gen_ai.prompt.0.content.
var (
	inputs = []string{"gen_ai.input.messages", "gen_ai.tool.call.arguments", "gen_ai.prompt", "gen_ai.prompt.", "llm.input_messages.", "ai.prompt.messages", "ai.prompt",
		"ai.toolCall.input", "ai.toolCall.args", "traceloop.entity.input", "input.value"}
	outputs = []string{"gen_ai.output.messages", "gen_ai.tool.call.result", "gen_ai.completion", "gen_ai.completion.", "llm.output_messages.", "ai.response.text", "ai.response.toolCalls",
		"ai.toolCall.output", "ai.toolCall.result", "traceloop.entity.output", "output.value"}
)

type attrs map[string]*commonpb.AnyValue

func attributes(in []*commonpb.KeyValue) attrs {
	out := make(attrs, len(in))
	for _, kv := range in {
		out[kv.GetKey()] = kv.GetValue()
	}
	return out
}

// text is the first of keys that holds a string.
func (a attrs) text(keys ...string) string {
	for _, key := range keys {
		if v := a[key].GetStringValue(); v != "" {
			return v
		}
	}
	return ""
}

// count is the first of keys that holds a number above zero.
func (a attrs) count(keys ...string) int64 {
	for _, key := range keys {
		n := a[key].GetIntValue()
		if d := a[key].GetDoubleValue(); n == 0 && d > 0 && d < maxTokens {
			n = int64(d)
		}
		if n > 0 {
			return min(n, maxTokens)
		}
	}
	return 0
}

// maxTokens is more than any call has, and small enough to add up.
const maxTokens = 1_000_000_000

func (a attrs) content(keys []string) string {
	for _, key := range keys {
		if group, ok := strings.CutSuffix(key, "."); ok {
			if text := a.messages(group); text != "" {
				return text
			}
			continue
		}
		if text := valueText(a[key]); text != "" {
			return text
		}
	}
	return ""
}

func id(raw []byte, size int) string {
	if len(raw) != size {
		return ""
	}
	out := hex.EncodeToString(raw)
	if strings.Trim(out, "0") == "" {
		return ""
	}
	return out
}

// label is a name fit to keep: redacted, on one line and bounded.
func label(text string) string {
	text = safetext.Truncate(text, 4*labelMax)
	return safetext.Truncate(strings.Join(strings.Fields(agentcontent.Clean(text)), " "), labelMax)
}

// Trace IDs are stored as UUIDs, which have the same 16 bytes.

// UUID writes a trace ID as a UUID.
func UUID(traceID string) string {
	return fmt.Sprintf("%s-%s-%s-%s-%s", traceID[:8], traceID[8:12], traceID[12:16], traceID[16:20], traceID[20:])
}

// ParseID reads a trace ID written as 32 hex digits or as a UUID.
func ParseID(text string) (string, bool) {
	text = strings.ToLower(strings.ReplaceAll(text, "-", ""))
	raw, err := hex.DecodeString(text)
	return text, err == nil && id(raw, 16) != ""
}
