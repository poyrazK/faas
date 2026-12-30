package agenttelemetry

import (
	"encoding/hex"
	"strings"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agenttrace"
	"github.com/onebox-faas/faas/pkg/api"
)

// requests writes a run's spans as OTLP trace exports, split where one would
// pass the bounds of a request.
func requests(service string, spans []agenttrace.Span) []*coltracepb.ExportTraceServiceRequest {
	var out []*coltracepb.ExportTraceServiceRequest
	var batch []*tracepb.Span
	size := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		out = append(out, &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
			Resource:   &resourcepb.Resource{Attributes: attributes([]agenttrace.Attr{{Key: "service.name", Value: service}})},
			ScopeSpans: []*tracepb.ScopeSpans{{Scope: &commonpb.InstrumentationScope{Name: "gregale.agent_run"}, Spans: batch}},
		}}})
		batch, size = nil, 0
	}
	for _, s := range spans {
		span := spanProto(s)
		n := proto.Size(span)
		if len(batch) == api.AgentTelemetryRequestSpansMax || size+n > api.AgentTelemetryRequestMaxBytes {
			flush()
		}
		batch, size = append(batch, span), size+n
	}
	flush()
	return out
}

func spanProto(s agenttrace.Span) *tracepb.Span {
	trace, _ := hex.DecodeString(s.TraceID)
	id, _ := hex.DecodeString(s.ID)
	parent, _ := hex.DecodeString(s.ParentID)
	out := &tracepb.Span{TraceId: trace, SpanId: id, ParentSpanId: parent, Name: text(s.Name), Kind: tracepb.Span_SPAN_KIND_INTERNAL,
		StartTimeUnixNano: uint64(max(s.Start.UnixNano(), 0)), EndTimeUnixNano: uint64(max(s.End.UnixNano(), 0)), Attributes: attributes(s.Attrs)}
	if s.Client {
		out.Kind = tracepb.Span_SPAN_KIND_CLIENT
	}
	if s.Failed {
		out.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: text(s.Message)}
	}
	if s.LinkTraceID != "" {
		linkTrace, _ := hex.DecodeString(s.LinkTraceID)
		linkSpan, _ := hex.DecodeString(s.LinkSpanID)
		out.Links = []*tracepb.Span_Link{{TraceId: linkTrace, SpanId: linkSpan}}
	}
	return out
}

func attributes(attrs []agenttrace.Attr) []*commonpb.KeyValue {
	out := make([]*commonpb.KeyValue, 0, len(attrs))
	for _, a := range attrs {
		v := &commonpb.AnyValue{}
		switch value := a.Value.(type) {
		case string:
			if value == "" {
				continue
			}
			v.Value = &commonpb.AnyValue_StringValue{StringValue: text(value)}
		case int64:
			v.Value = &commonpb.AnyValue_IntValue{IntValue: value}
		case bool:
			v.Value = &commonpb.AnyValue_BoolValue{BoolValue: value}
		default:
			continue
		}
		out = append(out, &commonpb.KeyValue{Key: a.Key, Value: v})
	}
	return out
}

// text keeps a string encodable: protobuf refuses invalid UTF-8.
func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }
