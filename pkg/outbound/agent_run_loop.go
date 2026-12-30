package outbound

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Loops (ADR-20261222121500 amendment 5): a run that keeps making the same
// tool calls and keeps getting the same results. A harness sends its whole
// conversation with every model call, so the gateway reads the loop from the
// request: it keeps no arguments, results or digests of them.

// ReasonAgentRunLoop rejects the model calls of a run stopped for a loop.
const ReasonAgentRunLoop = "agent_run_loop"

// runLoop is the loop a conversation ends in: Calls different tool calls, the
// last one to Tool, made Repeats times in a row.
type runLoop struct {
	Tool    string
	Repeats int
	Calls   int
}

// AgentRunLoopNote says what a recorded loop changed.
type AgentRunLoopNote struct {
	// First: the run had no loop on this tool before. Stopped: this record
	// is the one that stopped the run.
	First, Stopped bool
}

// AgentRunLoopStore marks a run's loops. The spend ledger may implement it.
type AgentRunLoopStore interface {
	NoteAgentRunLoop(ctx context.Context, run AgentRunIdentity, tool string, repeats, calls int, stop bool) (AgentRunLoopNote, error)
}

// loopEvent is a loop_detected event's metadata.
type loopEvent struct {
	Tool    string `json:"tool"`
	Repeats int    `json:"repeats"`
	Calls   int    `json:"calls"`
	Thread  string `json:"thread,omitempty"`
	// Stopped: the version's loop_limit was reached, and the run's further
	// model calls are refused.
	Stopped bool `json:"stopped,omitempty"`
}

// checkAgentRunLoop marks a loop the call's conversation ends in. It refuses
// the call, and every later one of the run, once the loop is as long as the
// version's loop_limit. Without a limit a loop is only marked, so a store
// error then refuses nothing.
func (h *Handler) checkAgentRunLoop(ctx context.Context, w http.ResponseWriter, run AgentRunIdentity, grant AgentRunGrant, ai *aiRequest, metricID string) bool {
	if grant.LoopStopped {
		h.refuseAgentRunLoop(w, metricID)
		return false
	}
	store, ok := h.AgentRunSpend.(AgentRunLoopStore)
	if !ok || ai == nil {
		return true
	}
	loop, found := findRunLoop(ai.body)
	if !found {
		return true
	}
	stop := grant.LoopLimit > 0 && loop.Repeats >= grant.LoopLimit
	note, err := store.NoteAgentRunLoop(ctx, run, loop.Tool, loop.Repeats, loop.Calls, stop)
	if err == nil && (note.First || note.Stopped) {
		thread, _ := runRequestSteps(run.RunID, ai.body)
		appendRunEvent(ctx, h.AgentRunSpend, run, api.AgentRunEventLoopDetected,
			loopEvent{Tool: loop.Tool, Repeats: loop.Repeats, Calls: loop.Calls, Thread: thread, Stopped: note.Stopped}, RunEventContent{})
	}
	if stop {
		h.refuseAgentRunLoop(w, metricID)
	}
	return !stop
}

// refuseAgentRunLoop answers 403, which SDKs do not retry.
func (h *Handler) refuseAgentRunLoop(w http.ResponseWriter, metricID string) {
	h.Metrics.ObserveRejection(metricID, ReasonAgentRunLoop)
	w.Header().Set("X-Gregale-Outbound-Rejection", ReasonAgentRunLoop)
	writeProblem(w, http.StatusForbidden, "outbound_agent_run_loop",
		"The agent run kept making the same tool calls with the same results, and its version's loop_limit stops it", "")
}

// loopCall is one tool call of a conversation and the text of its result.
type loopCall struct {
	id, name, args, result string
}

func (c loopCall) sameCall(o loopCall) bool { return c.name == o.name && c.args == o.args }

// findRunLoop reads the loop a model request's conversation ends in, if it is
// at least api.AgentRunLoopRepeatsMin long. It decodes only as much of the end
// as that needs, and more once there is one.
func findRunLoop(body []byte) (runLoop, bool) {
	items := conversationItems(body)
	loop, found := loopAtEnd(lastToolCalls(items, api.AgentRunLoopRepeatsMin*api.AgentRunLoopCallsMax))
	if !found {
		return runLoop{}, false
	}
	if longer, ok := loopAtEnd(lastToolCalls(items, api.AgentRunLoopLimitMax*api.AgentRunLoopCallsMax)); ok {
		loop = longer
	}
	return loop, true
}

// loopAtEnd finds the shortest cycle calls end in. The calls are compared
// first: results are long, and differ only when a loop makes progress.
func loopAtEnd(calls []loopCall) (runLoop, bool) {
	last := len(calls) - 1
	for size := 1; size <= api.AgentRunLoopCallsMax; size++ {
		if cycleLength(calls, size, loopCall.sameCall)/size < api.AgentRunLoopRepeatsMin {
			continue
		}
		n := cycleLength(calls, size, func(a, b loopCall) bool { return a.sameCall(b) && sameResult(a.result, b.result) })
		if repeats := n / size; repeats >= api.AgentRunLoopRepeatsMin {
			return runLoop{Tool: calls[last].name, Repeats: repeats, Calls: size}, true
		}
	}
	return runLoop{}, false
}

// cycleLength counts the calls at the end that repeat every size calls.
func cycleLength(calls []loopCall, size int, same func(a, b loopCall) bool) int {
	n := min(size, len(calls))
	for i := len(calls) - 1; i-size >= 0 && same(calls[i], calls[i-size]); i-- {
		n++
	}
	return n
}

// loopResultTimes are the times and durations in a result, which differ each
// time the same command runs.
var loopResultTimes = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{1,2}:\d{2}(:\d{2})?(\.\d+)?|\d+(\.\d+)?\s?(ns|µs|us|ms|s|sec|secs|seconds|m|min|mins|minutes)\b`)

func sameResult(a, b string) bool {
	if a == b {
		return true
	}
	// A result whose length is far off differs in more than its times.
	if d := len(a) - len(b); d > 64 || d < -64 {
		return false
	}
	return loopResultTimes.ReplaceAllString(a, "0") == loopResultTimes.ReplaceAllString(b, "0")
}

// conversationItems are a model request's messages, in the Chat, Responses,
// Anthropic, Bedrock Converse or Gemini format.
func conversationItems(body []byte) []json.RawMessage {
	var request struct {
		Messages []json.RawMessage `json:"messages"`
		Input    json.RawMessage   `json:"input"`
		Contents []json.RawMessage `json:"contents"`
	}
	if len(body) == 0 || json.Unmarshal(body, &request) != nil {
		return nil
	}
	items := request.Messages
	if len(items) == 0 {
		items = request.Contents
	}
	if len(items) == 0 && json.Unmarshal(request.Input, &items) != nil {
		return nil // a plain prompt
	}
	return items
}

// lastToolCalls returns the conversation's last limit tool calls, oldest
// first. A message someone wrote ends the search: what came before it was
// another request, such as the run this one continues.
func lastToolCalls(items []json.RawMessage, limit int) []loopCall {
	var calls []loopCall // newest first
	results := map[string]string{}
	var unnamed []string // results without an ID, newest first
	for i := len(items) - 1; i >= 0 && len(calls) < limit; i-- {
		part := readLoopItem(items[i])
		if part.written {
			break
		}
		for j := len(part.results) - 1; j >= 0; j-- {
			if r := part.results[j]; r.id != "" {
				results[r.id] = r.result
			} else {
				unnamed = append(unnamed, r.result)
			}
		}
		for j := len(part.calls) - 1; j >= 0; j-- {
			c := part.calls[j]
			if r, ok := results[c.id]; ok && c.id != "" {
				c.result = r
			} else if c.id == "" && c.result == "" && len(unnamed) > 0 {
				c.result, unnamed = unnamed[0], unnamed[1:]
			}
			calls = append(calls, c)
		}
	}
	for i, j := 0, len(calls)-1; i < j; i, j = i+1, j-1 {
		calls[i], calls[j] = calls[j], calls[i]
	}
	return calls
}

// loopItem is what one conversation item says about tools.
type loopItem struct {
	calls, results []loopCall
	// written: a user message without tool results.
	written bool
}

// loopBlock is one part of a message's content, in the formats that carry
// tool calls there: Anthropic's, Bedrock Converse's and Gemini's.
type loopBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	ToolUse   *struct {
		ID    string          `json:"toolUseId"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"toolUse"`
	ToolResult *struct {
		ID      string          `json:"toolUseId"`
		Content json.RawMessage `json:"content"`
	} `json:"toolResult"`
	FunctionCall *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
	FunctionResponse *struct {
		ID       string          `json:"id"`
		Response json.RawMessage `json:"response"`
		Parts    json.RawMessage `json:"parts"`
	} `json:"functionResponse"`
}

func readLoopItem(raw json.RawMessage) loopItem {
	var item struct {
		Role       string          `json:"role"`
		Type       string          `json:"type"`
		Name       string          `json:"name"`
		CallID     string          `json:"call_id"`
		Arguments  json.RawMessage `json:"arguments"`
		Input      json.RawMessage `json:"input"`
		Action     json.RawMessage `json:"action"`
		Output     json.RawMessage `json:"output"`
		ToolCallID string          `json:"tool_call_id"`
		Content    json.RawMessage `json:"content"`
		Parts      json.RawMessage `json:"parts"`
		ToolCalls  []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"function"`
			Custom struct {
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"custom"`
		} `json:"tool_calls"`
	}
	var out loopItem
	if json.Unmarshal(raw, &item) != nil {
		return out
	}
	call := func(id, name string, args json.RawMessage) {
		if name = loopToolName(name); name != "" {
			out.calls = append(out.calls, loopCall{id: id, name: name, args: canonicalArguments(args)})
		}
	}
	result := func(id string, content json.RawMessage) {
		out.results = append(out.results, loopCall{id: id, result: resultText(content)})
	}
	switch {
	case item.ToolCallID != "":
		result(item.ToolCallID, item.Content)
		return out
	case strings.HasSuffix(item.Type, "_call_output"):
		result(item.CallID, item.Output)
		return out
	case strings.HasSuffix(item.Type, "_call"):
		name, args := item.Name, item.Arguments
		rest, itemResult := builtInCall(raw)
		if name == "" {
			name = strings.TrimSuffix(item.Type, "_call") // a built-in tool, such as local_shell
		}
		for _, other := range []json.RawMessage{item.Input, item.Action} {
			if len(args) == 0 {
				args = other
			}
		}
		if len(args) == 0 {
			args = rest
		}
		call(item.CallID, name, args)
		if len(out.calls) == 1 {
			out.calls[0].result = itemResult
		}
		return out
	}
	for _, c := range item.ToolCalls {
		if c.Function.Name != "" {
			call(c.ID, c.Function.Name, c.Function.Arguments)
		} else {
			call(c.ID, c.Custom.Name, c.Custom.Input)
		}
	}
	for _, content := range []json.RawMessage{item.Content, item.Parts} {
		var blocks []loopBlock
		if len(content) == 0 || json.Unmarshal(content, &blocks) != nil {
			continue // text
		}
		for _, b := range blocks {
			switch {
			case b.Type == "tool_use":
				call(b.ID, b.Name, b.Input)
			case b.ToolUse != nil:
				call(b.ToolUse.ID, b.ToolUse.Name, b.ToolUse.Input)
			case b.FunctionCall != nil:
				call(b.FunctionCall.ID, b.FunctionCall.Name, b.FunctionCall.Args)
			case b.Type == "tool_result":
				result(b.ToolUseID, b.Content)
			case b.ToolResult != nil:
				result(b.ToolResult.ID, b.ToolResult.Content)
			case b.FunctionResponse != nil:
				result(b.FunctionResponse.ID, b.FunctionResponse.Response)
				if len(b.FunctionResponse.Parts) > 0 {
					out.results[len(out.results)-1].result += resultText(b.FunctionResponse.Parts)
				}
			}
		}
	}
	out.written = item.Role == "user" && len(out.results) == 0
	return out
}

// loopToolName bounds a name for its column and its event.
func loopToolName(name string) string {
	name = strings.ReplaceAll(strings.ToValidUTF8(plainJSON(name), ""), "\x00", "")
	return safetext.Truncate(name, api.AgentRunLoopToolNameMax)
}

// canonicalArguments renders arguments alike whatever the order of their
// keys, and whether they came as an object or as its JSON in a string.
func canonicalArguments(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		raw = json.RawMessage(text)
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

// builtInCall reads a Responses item of a tool that OpenAI runs itself. Each
// such tool names its arguments in its own way and may carry its result, so
// everything else that the item says is the arguments.
func builtInCall(raw json.RawMessage) (args json.RawMessage, result string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, ""
	}
	for _, name := range []string{"output", "outputs", "result", "results", "error"} {
		if v := fields[name]; len(v) > 0 && string(v) != "null" {
			result += resultText(v)
		}
		delete(fields, name)
	}
	for _, name := range []string{"id", "call_id", "status", "type"} {
		delete(fields, name)
	}
	args, _ = json.Marshal(fields)
	return args, result
}

// resultText is a result's text, or its JSON when it has none. A part that is
// not text, such as a screenshot, stands as its hash: it is long, and a run
// that sees another image makes progress.
func resultText(raw json.RawMessage) string {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		if text := messageText(raw); text != "" {
			return text
		}
		return string(raw)
	}
	var out strings.Builder
	for _, part := range parts {
		var text string
		if json.Unmarshal(part["text"], &text) == nil {
			out.WriteString(text)
			continue
		}
		delete(part, "cache_control") // a harness moves it to its last message
		encoded, _ := json.Marshal(part)
		sum := sha256.Sum256(encoded)
		out.WriteString("\x00" + hex.EncodeToString(sum[:]))
	}
	return out.String()
}
