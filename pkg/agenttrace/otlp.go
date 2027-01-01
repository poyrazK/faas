package agenttrace

import (
	"encoding/json"
	"strconv"
	"time"
)

// OTLP/JSON, as a collector's /v1/traces takes it. The protobuf library's JSON
// writes trace and span IDs in base64, which OTLP does not allow, so the few
// messages a trace needs are written here.

type otlpRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpAttr `json:"attributes"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpScope struct {
	Name string `json:"name"`
}

type otlpSpan struct {
	TraceID    string     `json:"traceId"`
	SpanID     string     `json:"spanId"`
	ParentID   string     `json:"parentSpanId,omitempty"`
	Name       string     `json:"name"`
	Kind       int        `json:"kind"`
	Start      string     `json:"startTimeUnixNano"`
	End        string     `json:"endTimeUnixNano"`
	Attributes []otlpAttr `json:"attributes"`
	Links      []otlpLink `json:"links,omitempty"`
	Status     otlpStatus `json:"status"`
}

type otlpLink struct {
	TraceID string `json:"traceId"`
	SpanID  string `json:"spanId"`
}

type otlpStatus struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type otlpAttr struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

type otlpValue struct {
	String *string `json:"stringValue,omitempty"`
	Int    *string `json:"intValue,omitempty"`
	Bool   *bool   `json:"boolValue,omitempty"`
}

const (
	otlpKindInternal = 1
	otlpKindClient   = 3
	otlpStatusError  = 2
)

// OTLP writes spans as the JSON body of an OTLP trace export. service is the
// resource's service.name.
func OTLP(service string, spans []Span) ([]byte, error) {
	out := make([]otlpSpan, 0, len(spans))
	for _, s := range spans {
		span := otlpSpan{TraceID: s.TraceID, SpanID: s.ID, ParentID: s.ParentID, Name: s.Name, Kind: otlpKindInternal,
			Start: nanos(s.Start), End: nanos(s.End), Attributes: otlpAttrs(s.Attrs)}
		if s.Client {
			span.Kind = otlpKindClient
		}
		if s.Failed {
			span.Status = otlpStatus{Code: otlpStatusError, Message: s.Message}
		}
		if s.LinkTraceID != "" {
			span.Links = []otlpLink{{TraceID: s.LinkTraceID, SpanID: s.LinkSpanID}}
		}
		out = append(out, span)
	}
	return json.Marshal(otlpRequest{ResourceSpans: []otlpResourceSpans{{
		Resource:   otlpResource{Attributes: otlpAttrs([]Attr{{"service.name", service}})},
		ScopeSpans: []otlpScopeSpans{{Scope: otlpScope{Name: "gregale.agent_run"}, Spans: out}},
	}}})
}

func otlpAttrs(attrs []Attr) []otlpAttr {
	out := make([]otlpAttr, 0, len(attrs))
	for _, a := range attrs {
		var v otlpValue
		switch value := a.Value.(type) {
		case string:
			if value == "" {
				continue
			}
			v.String = &value
		case int64:
			text := itoa(value)
			v.Int = &text
		case bool:
			v.Bool = &value
		default:
			continue
		}
		out = append(out, otlpAttr{Key: a.Key, Value: v})
	}
	return out
}

func nanos(t time.Time) string { return itoa(t.UnixNano()) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
