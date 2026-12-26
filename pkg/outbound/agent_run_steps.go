package outbound

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// The steps between a run's model calls (ADR-20261222121500 amendment 2). A
// harness runs most of its tools inside the run's own machine, where the
// gateway sees nothing. The model's answer names each call with an ID, though,
// and the harness's next request returns the result under that ID, so the two
// model_call events together say which tools ran, for how long at most, and
// which failed. Arguments and results are not kept here.

// runToolCallIDMaxBytes bounds a call's ID. With it a model_call event with
// OutboundAIToolCallsPerResponseMax calls and results stays under the 4 KiB an
// event may hold.
const runToolCallIDMaxBytes = 48

// runToolCall is a tool the model's answer called.
type runToolCall struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// runToolResult is a tool result a model call sent back. Error is set only by
// the formats that mark a failed tool: Anthropic's and Bedrock Converse's.
type runToolResult struct {
	ID    string `json:"id"`
	Error bool   `json:"error,omitempty"`
}

// plainJSON replaces the ASCII characters that JSON escapes, so a string's
// length is its length in an event.
func plainJSON(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("\"\\<>&", r) {
			return '_'
		}
		return r
	}, s)
}

func runToolCalls(tools *aiToolCalls) []runToolCall {
	var out []runToolCall
	for _, call := range tools.calls {
		if call.name != "" {
			out = append(out, runToolCall{ID: call.id, Name: plainJSON(call.name)})
		}
	}
	return out
}

// runRequestSteps reads the conversation's thread and the tool results a
// request adds since the model's last answer. A harness sends the whole
// conversation each time, so only its first and its last items are decoded.
func runRequestSteps(runID string, body []byte) (thread string, results []runToolResult) {
	var request struct {
		Messages []json.RawMessage `json:"messages"`
		Input    json.RawMessage   `json:"input"`
		Contents []json.RawMessage `json:"contents"`
	}
	if len(body) == 0 || json.Unmarshal(body, &request) != nil {
		return "", nil
	}
	items := request.Messages
	if len(items) == 0 {
		items = request.Contents
	}
	if len(items) == 0 && json.Unmarshal(request.Input, &items) != nil {
		return "", nil // a plain prompt
	}
	start := len(items)
	for start > 0 && !rawFromModel(items[start-1]) {
		start--
	}
	for _, item := range items[start:] {
		results = appendToolResults(results, item)
	}
	return runThread(runID, items), results[:min(len(results), api.OutboundAIToolCallsPerResponseMax)]
}

func rawFromModel(item json.RawMessage) bool {
	var head struct {
		Role string `json:"role"`
		Type string `json:"type"`
	}
	return json.Unmarshal(item, &head) == nil && fromModel(map[string]any{"role": head.Role, "type": head.Type})
}

// runThread labels a conversation by its first user message, which every call
// of it repeats. The digest is salted with the run and says nothing about the
// text. A harness that rewrites its history starts a new thread.
func runThread(runID string, items []json.RawMessage) string {
	for _, item := range items {
		var head struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
			Parts   json.RawMessage `json:"parts"`
		}
		if json.Unmarshal(item, &head) != nil || head.Role != "user" {
			continue
		}
		text := messageText(head.Content) + messageText(head.Parts)
		if text == "" {
			continue
		}
		sum := sha256.Sum256([]byte(runID + "\x00" + text))
		return hex.EncodeToString(sum[:4])
	}
	return ""
}

// messageText is a message's text alone: a harness moves its cache markers
// between calls, so the raw JSON of one message changes.
func messageText(raw json.RawMessage) string {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		out.WriteString(part.Text)
	}
	return out.String()
}

// appendToolResults reads the tool results of one conversation item, in the
// Chat, Responses, Anthropic, Bedrock Converse or Gemini format.
func appendToolResults(results []runToolResult, raw json.RawMessage) []runToolResult {
	var item struct {
		Type       string          `json:"type"`
		CallID     string          `json:"call_id"`
		ToolCallID string          `json:"tool_call_id"`
		Content    json.RawMessage `json:"content"`
		Parts      json.RawMessage `json:"parts"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return results
	}
	add := func(id string, failed bool) {
		if id = sanitizeAIToolCallID(id); id != "" {
			results = append(results, runToolResult{ID: id, Error: failed})
		}
	}
	add(item.ToolCallID, false)
	if strings.HasSuffix(item.Type, "_output") {
		add(item.CallID, false)
	}
	var blocks []struct {
		Type       string `json:"type"`
		ToolUseID  string `json:"tool_use_id"`
		IsError    bool   `json:"is_error"`
		ToolResult *struct {
			ToolUseID string `json:"toolUseId"`
			Status    string `json:"status"`
		} `json:"toolResult"`
		FunctionResponse *struct {
			ID string `json:"id"`
		} `json:"functionResponse"`
	}
	for _, content := range []json.RawMessage{item.Content, item.Parts} {
		blocks = nil
		if len(content) == 0 || json.Unmarshal(content, &blocks) != nil {
			continue // text, or a shape this does not know
		}
		for _, block := range blocks {
			switch {
			case block.Type == "tool_result":
				add(block.ToolUseID, block.IsError)
			case block.ToolResult != nil:
				add(block.ToolResult.ToolUseID, block.ToolResult.Status == "error")
			case block.FunctionResponse != nil:
				add(block.FunctionResponse.ID, false)
			}
		}
	}
	return results
}
