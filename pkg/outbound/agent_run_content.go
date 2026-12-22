package outbound

import (
	"bytes"
	"encoding/json"
	"mime"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
)

// Recorded content of agent runs (ADR-20261222121500 amendment 1): for a
// version with record_content the gateway keeps, redacted, a tool call's
// arguments and result, and a model call's new messages and answer.

// RunEventContent is what one event read and wrote, already redacted.
type RunEventContent struct {
	Input, Output agentcontent.Part
}

// runModelCapture holds a run's model call until it settles.
type runModelCapture struct {
	request     []byte
	contentType string
	response    []byte
	cut         bool
}

func newRunModelCapture(ai *aiRequest, contentType string) *runModelCapture {
	c := &runModelCapture{contentType: contentType}
	if ai != nil {
		c.request = ai.body
	}
	return c
}

func (c *runModelCapture) Write(p []byte) {
	room := api.AgentRunContentCaptureMaxBytes - len(c.response)
	if len(p) > room {
		p, c.cut = p[:room], true
	}
	c.response = append(c.response, p...)
}

// content is the call's new messages and answer. A nil capture has none.
func (c *runModelCapture) content() RunEventContent {
	if c == nil {
		return RunEventContent{}
	}
	out := RunEventContent{Input: agentcontent.Text(newModelMessages(c.request)), Output: agentcontent.Text(modelAnswer(c.response, c.contentType))}
	out.Output.Truncated = out.Output.Truncated || c.cut
	return out
}

// newModelMessages renders the messages a request adds since the model's last
// answer. A harness sends its whole conversation with every call, so the
// earlier ones are on the run's earlier events. The system prompt and the
// tool declarations are left out. A body in another shape renders nothing.
func newModelMessages(body []byte) string {
	var request struct {
		Messages json.RawMessage `json:"messages"`
		Input    json.RawMessage `json:"input"`
		Contents json.RawMessage `json:"contents"`
	}
	if json.Unmarshal(body, &request) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{request.Messages, request.Input, request.Contents} {
		if len(raw) == 0 {
			continue
		}
		var prompt string
		if json.Unmarshal(raw, &prompt) == nil {
			return prompt
		}
		var items []map[string]any
		if json.Unmarshal(raw, &items) != nil {
			return ""
		}
		end := len(items)
		for end > 0 && fromModel(items[end-1]) { // a prefilled answer
			end--
		}
		start := end
		for start > 0 && !fromModel(items[start-1]) {
			start--
		}
		var text strings.Builder
		for _, item := range items[start:end] {
			switch item["role"] {
			case "system", "developer":
				continue
			}
			writeContent(&text, item)
		}
		return strings.TrimSpace(text.String())
	}
	return ""
}

// fromModel reports whether a conversation item is the model's own: an
// assistant turn, or a Responses item such as reasoning or a tool call.
func fromModel(item map[string]any) bool {
	if role, ok := item["role"].(string); ok && role != "" {
		return role == "assistant" || role == "model"
	}
	kind, _ := item["type"].(string)
	return kind != "" && !strings.HasSuffix(kind, "_output")
}

// writeContent renders a message, a part or a tool result as text, one part
// to a line. Media becomes its kind, and a tool call "[name(arguments)]".
func writeContent(text *strings.Builder, v any) {
	switch v := v.(type) {
	case string:
		if agentcontent.IsBlob(v) {
			v = agentcontent.Blob(v)
		}
		if v != "" {
			text.WriteString(v + "\n")
		}
	case []any:
		for _, part := range v {
			writeContent(text, part)
		}
	case map[string]any:
		writeContentPart(text, v)
	}
}

func writeContentPart(text *strings.Builder, part map[string]any) {
	kind, _ := part["type"].(string)
	switch kind {
	case "thinking", "redacted_thinking", "reasoning":
		return
	case "image", "image_url", "input_image", "document", "file", "input_file", "input_audio", "audio":
		text.WriteString("[" + kind + "]\n")
		return
	}
	if name, arguments, ok := toolCall(part); ok {
		text.WriteString("[" + name + "(" + arguments + ")]\n")
		return
	}
	for _, key := range []string{"text", "content", "output", "parts", "tool_calls", "message", "refusal"} {
		if part[key] != nil {
			writeContent(text, part[key])
		}
	}
	if part["inlineData"] != nil || part["inline_data"] != nil {
		text.WriteString("[inline data]\n")
	}
	if result, ok := part["functionResponse"].(map[string]any); ok {
		text.WriteString(jsonText(result["response"]) + "\n")
	}
}

// toolCall reads a tool call part in the Anthropic, Responses, chat or Gemini
// format.
func toolCall(part map[string]any) (name, arguments string, ok bool) {
	call := part
	for _, key := range []string{"function", "functionCall"} {
		if nested, isMap := part[key].(map[string]any); isMap {
			call = nested
		}
	}
	name, _ = call["name"].(string)
	for _, key := range []string{"input", "arguments", "args"} {
		if value, found := call[key]; found && name != "" {
			if s, isText := value.(string); isText {
				return name, s, true
			}
			return name, jsonText(value), true
		}
	}
	return "", "", false
}

func jsonText(v any) string {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// modelAnswer is the text and tool calls of a model's response, streamed or
// not. A JSON response with neither, such as a provider's error, is returned
// as it is; any other media type has no answer.
func modelAnswer(body []byte, contentType string) string {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	var text strings.Builder
	switch {
	case mediaType == "text/event-stream":
		for line := range bytes.SplitSeq(body, []byte("\n")) {
			if payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
				appendAnswerEvent(&text, bytes.TrimSpace(payload))
			}
		}
	case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
		var answer struct {
			Content []any `json:"content"`
			Output  any   `json:"output"`
		}
		if json.Unmarshal(body, &answer) == nil {
			writeContent(&text, answer.Content)
			writeContent(&text, answer.Output)
		}
		if text.Len() == 0 {
			appendOutputText(&text, body)
		}
		if text.Len() == 0 {
			text.Write(body)
		}
	}
	return strings.TrimSpace(text.String())
}

// appendAnswerEvent adds one stream event. Anthropic and Responses streams
// carry tool calls in events of their own; the rest is output text.
func appendAnswerEvent(text *strings.Builder, payload []byte) {
	var event struct {
		Type         string          `json:"type"`
		ContentBlock map[string]any  `json:"content_block"`
		Item         map[string]any  `json:"item"`
		Delta        json.RawMessage `json:"delta"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return
	}
	switch event.Type {
	case "content_block_start":
		if name, _ := event.ContentBlock["name"].(string); name != "" {
			text.WriteString("\n[" + name + "] ")
		}
	case "content_block_delta":
		var delta struct {
			Type        string `json:"type"`
			PartialJSON string `json:"partial_json"`
		}
		if json.Unmarshal(event.Delta, &delta) == nil && delta.Type == "input_json_delta" {
			text.WriteString(delta.PartialJSON)
			return
		}
		appendOutputText(text, payload)
	case "response.output_item.done":
		if name, arguments, ok := toolCall(event.Item); ok {
			text.WriteString("\n[" + name + "(" + arguments + ")]\n")
		}
	case "error", "response.failed":
		text.Write(payload)
	default:
		appendOutputText(text, payload)
	}
}
