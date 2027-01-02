// Package agenttrace turns the timeline of a hosted agent run
// (ADR-20261222121500) into a tree of spans, named as OpenTelemetry's GenAI
// conventions name them, and writes it as OTLP/JSON. The run is the root, its
// model calls are below it, and each tool is below the model call that asked
// for it when the timeline links the two.
package agenttrace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Span is one step of a run. IDs are lowercase hex.
type Span struct {
	TraceID, ID, ParentID string
	Name                  string
	// Client marks a call that left the agent, to a model or a tool.
	Client     bool
	Start, End time.Time
	// Failed sets the span's error status, and Message says why.
	Failed  bool
	Message string
	Attrs   []Attr
	// LinkTraceID and LinkSpanID name a span of another trace that caused
	// this one.
	LinkTraceID, LinkSpanID string
}

// Attr is a span attribute; Value is a string, an int64 or a bool.
type Attr struct {
	Key   string
	Value any
}

// TraceID is the trace of a run: its UUID, which is a valid W3C trace ID. It
// is empty for an ID that is not a UUID.
func TraceID(runID string) string {
	id, err := uuid.Parse(runID)
	if err != nil || id == uuid.Nil {
		return ""
	}
	return hex.EncodeToString(id[:])
}

// CallSpanID is the span of a call to one of Gregale's tools, by the call's ID
// on the timeline.
func CallSpanID(runID, callID string) string { return spanID(runID, "call:"+callID) }

// spanID names a step of a run. The same step always has the same ID, so
// exporting a run twice gives the same spans.
func spanID(runID, step string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + step))
	return hex.EncodeToString(sum[:8])
}

type eventData struct {
	CallID            string `json:"call_id"`
	Tool              string `json:"tool"`
	Status            string `json:"status"`
	Reason            string `json:"reason"`
	ApprovalID        string `json:"approval_id"`
	Outcome           string `json:"outcome"`
	DurationMS        int64  `json:"duration_ms"`
	FirstByteMS       int64  `json:"first_byte_ms"`
	Provider          string `json:"provider"`
	Model             string `json:"model"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	CostMillicents    int64  `json:"cost_millicents"`
	Cached            bool   `json:"cached"`
	Thread            string `json:"thread"`
	Repeats           int64  `json:"repeats"`
	ToolCalls         []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"tool_calls"`
	ToolResults []struct {
		ID    string `json:"id"`
		Error bool   `json:"error"`
	} `json:"tool_results"`
}

// openStep is a step whose end has not been read yet.
type openStep struct {
	name, parent string
	start        time.Time
}

type builder struct {
	run   api.AgentRun
	trace string
	root  string
	spans []Span
	// tools are the harness's open tool calls, calls the gateway's, and
	// approvals the open approvals, each by its ID.
	tools, calls, approvals map[string]openStep
	contents                map[int64]Content
	// looped counts the run's loop_detected events; the first is on the root.
	looped int
}

// Content is what a step read and wrote, as the timeline recorded it: redacted
// text (ADR-20261222121500 amendment 1). An empty side was not recorded.
type Content struct {
	Input, Output string
}

// Build returns the spans of a run, the root first. events is its timeline in
// order. Steps without an end are left out: a tool whose result the harness
// never sent back, or a call the run's end cut off. A run whose ID is not a
// UUID has no spans.
func Build(run api.AgentRun, events []api.AgentRunEvent) []Span {
	return BuildWithContent(run, events, nil)
}

// BuildWithContent is Build with the recorded content of the run's events, by
// their seq, on the spans of its model calls and Gregale tools.
func BuildWithContent(run api.AgentRun, events []api.AgentRunEvent, contents map[int64]Content) []Span {
	b := &builder{run: run, contents: contents, trace: TraceID(run.ID), root: spanID(run.ID, "run"),
		tools: map[string]openStep{}, calls: map[string]openStep{}, approvals: map[string]openStep{}}
	if b.trace == "" {
		return nil
	}
	b.spans = []Span{b.rootSpan(events)}
	for _, e := range events {
		var d eventData
		if json.Unmarshal(e.Data, &d) == nil {
			b.add(e, d)
		}
	}
	return b.spans
}

func (b *builder) rootSpan(events []api.AgentRunEvent) Span {
	run := b.run
	s := Span{TraceID: b.trace, ID: b.root, Name: "invoke_agent " + run.Agent, Start: run.QueuedAt, Attrs: []Attr{
		{"gen_ai.operation.name", "invoke_agent"}, {"gen_ai.agent.name", run.Agent}, {"gen_ai.agent.id", run.AgentID},
		{"gregale.agent.version", int64(run.AgentVersion)}, {"gregale.agent_run.id", run.ID}, {"gregale.agent_run.state", run.State},
		{"gregale.agent_run.trigger", run.Trigger}}}
	if run.StartedAt != nil {
		s.Start = *run.StartedAt
	}
	s.End = s.Start
	if len(events) > 0 && events[len(events)-1].At.After(s.End) {
		s.End = events[len(events)-1].At
	}
	if run.FinishedAt != nil {
		s.End = *run.FinishedAt
	}
	if run.Outcome != nil && run.Outcome.Code != "" {
		s.Attrs = append(s.Attrs, Attr{"gregale.agent_run.outcome", run.Outcome.Code})
		s.Message = run.Outcome.Code
	}
	s.Failed = run.FinishedAt != nil && run.State != "succeeded" && run.State != "cancelled"
	if !s.Failed {
		s.Message = ""
	}
	if run.Caller != nil {
		s.LinkTraceID, s.LinkSpanID = run.Caller.TraceID, run.Caller.SpanID
	}
	if run.Usage != nil {
		s.Attrs = append(s.Attrs, Attr{"gregale.ai.cost_millicents", run.Usage.ModelSpendMillicents})
	}
	return s
}

func (b *builder) add(e api.AgentRunEvent, d eventData) {
	switch e.Type {
	case api.AgentRunEventModelCall:
		b.modelCall(e, d)
	case api.AgentRunEventModelCallRefused:
		b.spans = append(b.spans, Span{TraceID: b.trace, ID: spanID(b.run.ID, "event:"+itoa(e.Seq)), ParentID: b.root, Name: strings.TrimSpace("chat " + d.Model),
			Client: true, Start: e.At, End: e.At, Failed: true, Message: "refused: " + d.Reason,
			Attrs: []Attr{{"gen_ai.operation.name", "chat"}, {"gen_ai.provider.name", d.Provider}, {"gen_ai.request.model", d.Model}, {"error.type", d.Reason}}})
	case api.AgentRunEventToolStarted:
		b.calls[d.CallID] = openStep{name: d.Tool, parent: b.root, start: e.At}
	case api.AgentRunEventToolFinished:
		if call, ok := b.calls[d.CallID]; ok {
			delete(b.calls, d.CallID)
			b.tool("call:"+d.CallID, d.CallID, call, e.At, d.Status != "ok", d.Status)
			b.last().addText("gen_ai.tool.call.arguments", b.contents[e.Seq].Input)
			b.last().addText("gen_ai.tool.call.result", b.contents[e.Seq].Output)
		}
	case api.AgentRunEventToolRefused:
		b.tool("event:"+itoa(e.Seq), d.CallID, openStep{name: d.Tool, parent: b.root, start: e.At}, e.At, true, "refused: "+d.Reason)
	case api.AgentRunEventLoopDetected:
		if b.looped == 0 {
			b.spans[0].Attrs = append(b.spans[0].Attrs, Attr{"gregale.agent_run.loop.tool", d.Tool}, Attr{"gregale.agent_run.loop.repeats", d.Repeats})
		}
		b.looped++
	case api.AgentRunEventApprovalRequested:
		b.approvals[d.ApprovalID] = openStep{name: d.Tool, parent: b.root, start: e.At}
	case api.AgentRunEventApprovalClosed:
		if a, ok := b.approvals[d.ApprovalID]; ok {
			delete(b.approvals, d.ApprovalID)
			b.spans = append(b.spans, Span{TraceID: b.trace, ID: spanID(b.run.ID, "approval:"+d.ApprovalID), ParentID: a.parent,
				Name: "approval " + a.name, Start: a.start, End: e.At,
				Attrs: []Attr{{"gen_ai.tool.name", a.name}, {"gregale.approval.outcome", d.Outcome}}})
		}
	}
}

// modelCall adds the call, and the tools whose results it sent back: each ran
// from the answer that asked for it until this call.
func (b *builder) modelCall(e api.AgentRunEvent, d eventData) {
	start := e.At.Add(-time.Duration(d.DurationMS) * time.Millisecond)
	for _, result := range d.ToolResults {
		if tool, ok := b.tools[result.ID]; ok {
			delete(b.tools, result.ID)
			b.tool("tool:"+result.ID, result.ID, tool, later(start, tool.start), result.Error, "the harness reported an error")
		}
	}
	id := spanID(b.run.ID, "event:"+itoa(e.Seq))
	s := Span{TraceID: b.trace, ID: id, ParentID: b.root, Name: strings.TrimSpace("chat " + d.Model), Client: true, Start: start, End: e.At,
		Failed: d.Outcome == "error", Attrs: []Attr{{"gen_ai.operation.name", "chat"}, {"gen_ai.provider.name", d.Provider},
			{"gen_ai.response.model", d.Model}, {"gen_ai.usage.input_tokens", d.InputTokens}, {"gen_ai.usage.output_tokens", d.OutputTokens},
			{"gen_ai.usage.cache_read.input_tokens", d.CachedInputTokens}, {"gregale.ai.cost_millicents", d.CostMillicents},
			{"gregale.ai.outcome", d.Outcome}}}
	if d.FirstByteMS > 0 {
		s.Attrs = append(s.Attrs, Attr{"gregale.ai.first_byte_ms", d.FirstByteMS})
	}
	if d.Cached {
		s.Attrs = append(s.Attrs, Attr{"gregale.ai.response_cache_hit", true})
	}
	if d.Thread != "" {
		s.Attrs = append(s.Attrs, Attr{"gregale.agent_run.thread", d.Thread})
	}
	s.addText("gen_ai.input.messages", message("user", b.contents[e.Seq].Input))
	s.addText("gen_ai.output.messages", message("assistant", b.contents[e.Seq].Output))
	b.spans = append(b.spans, s)
	for _, call := range d.ToolCalls {
		if call.ID != "" {
			b.tools[call.ID] = openStep{name: call.Name, parent: id, start: e.At}
		}
	}
}

func (b *builder) tool(step, callID string, tool openStep, end time.Time, failed bool, why string) {
	s := Span{TraceID: b.trace, ID: spanID(b.run.ID, step), ParentID: tool.parent, Name: "execute_tool " + tool.name, Start: tool.start, End: end,
		Failed: failed, Attrs: []Attr{{"gen_ai.operation.name", "execute_tool"}, {"gen_ai.tool.name", tool.name}}}
	if callID != "" {
		s.Attrs = append(s.Attrs, Attr{"gen_ai.tool.call.id", callID})
	}
	if failed {
		s.Message = why
	}
	b.spans = append(b.spans, s)
}

func (b *builder) last() *Span { return &b.spans[len(b.spans)-1] }

func (s *Span) addText(key, value string) {
	if value != "" {
		s.Attrs = append(s.Attrs, Attr{key, value})
	}
}

// message writes text as the GenAI conventions' list of messages. The
// timeline keeps a call's new messages as one text, so it is one message.
func message(role, text string) string {
	if text == "" {
		return ""
	}
	type part struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	raw, err := json.Marshal([]struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}{{Role: role, Parts: []part{{Type: "text", Content: text}}}})
	if err != nil {
		return ""
	}
	return string(raw)
}

func later(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}
