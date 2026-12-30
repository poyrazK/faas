package outbound

import (
	"bytes"
	"encoding/json"
	"mime"
	"slices"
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
	return RunEventContent{Input: agentcontent.Bound(newModelMessages(c.request), false),
		Output: agentcontent.Bound(modelAnswer(c.response, c.contentType, c.cut), c.cut)}
}

// newModelMessages renders the messages a request adds since the model's last
// answer. A harness sends its whole conversation with every call, so the
// earlier ones are on the run's earlier events. The system prompt and the
// tool declarations are left out. A body in another shape renders nothing.
// The text is already redacted, message by message: what surrounds a JSON
// message would hide that it is one.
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
			return agentcontent.Clean(prompt)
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

// writeContent renders a message, a part or a tool result as redacted text,
// one part to a line. Media becomes its kind, and a tool call "[name(arguments)]".
func writeContent(text *strings.Builder, v any) {
	switch v := v.(type) {
	case string:
		if agentcontent.IsBlob(v) {
			v = agentcontent.Blob(v)
		}
		if v != "" {
			text.WriteString(agentcontent.Clean(v) + "\n")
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
	if thought, _ := part["thought"].(bool); thought {
		return // Gemini's reasoning
	}
	kind, _ := part["type"].(string)
	switch kind {
	case "thinking", "redacted_thinking", "reasoning":
		return
	case "image", "image_url", "input_image", "document", "file", "input_file", "input_audio", "audio":
		text.WriteString("[" + kind + "]\n")
		return
	}
	if name, arguments, ok := toolCall(part); ok {
		text.WriteString(toolCallText(name, arguments) + "\n")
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
		text.WriteString(agentcontent.Clean(jsonText(result["response"])) + "\n")
	}
}

// toolCallText renders a tool call. The arguments are redacted on their own:
// inside the brackets they would no longer be a JSON document.
func toolCallText(name, arguments string) string {
	return "[" + agentcontent.Clean(name) + "(" + agentcontent.Clean(arguments) + ")]"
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
// not, already redacted. A JSON response with neither has only its error, if
// it reports one: the rest may be reasoning or file data. cut says the end of
// the response is missing.
func modelAnswer(body []byte, contentType string, cut bool) string {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	switch {
	case mediaType == "text/event-stream":
		var stream answerStream
		for line := range bytes.SplitSeq(body, []byte("\n")) {
			if payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
				stream.add(bytes.TrimSpace(payload))
			}
		}
		return stream.text(cut)
	case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
		return jsonAnswer(body)
	}
	return ""
}

func jsonAnswer(body []byte) string {
	var answer struct {
		Content    []any `json:"content"`
		Output     any   `json:"output"`
		Choices    []any `json:"choices"`
		Candidates []any `json:"candidates"`
	}
	var text strings.Builder
	if json.Unmarshal(body, &answer) != nil {
		return ""
	}
	for _, v := range []any{answer.Content, answer.Output, answer.Choices, answer.Candidates} {
		writeContent(&text, v)
	}
	if answer.Content == nil && answer.Output == nil && answer.Choices == nil && answer.Candidates == nil {
		// Transcriptions, and a count of images or embeddings.
		var other strings.Builder
		appendOutputText(&other, body)
		text.WriteString(agentcontent.Clean(other.String()))
	}
	if text.Len() == 0 {
		text.WriteString(answerError(body))
	}
	return strings.TrimSpace(text.String())
}

// answerError is the error a provider or the gateway answered with.
func answerError(body []byte) string {
	var fields map[string]any
	if json.Unmarshal(body, &fields) != nil {
		return ""
	}
	out := map[string]any{}
	for _, key := range []string{"error", "code", "title", "detail", "message"} {
		if fields[key] != nil {
			out[key] = fields[key]
		}
	}
	if len(out) == 0 {
		return ""
	}
	return agentcontent.Clean(jsonText(out))
}

// answerStream collects a streamed answer. Text and tool calls arrive in
// pieces, so each is redacted once it is whole.
type answerStream struct {
	done  strings.Builder
	prose strings.Builder
	calls []*streamedCall
	// heard, when set, gets each piece of text as it arrives, and "" when a
	// tool call interrupts it.
	heard func(text string)
	// called, when set, gets the name of each tool as it is asked for.
	called func(tool string)
}

type streamedCall struct {
	index     int
	name      string
	arguments strings.Builder
}

// call starts a tool call, or adds to the one at index when name is empty.
func (s *answerStream) call(index int, name, arguments string) {
	if name == "" {
		for _, c := range slices.Backward(s.calls) {
			if c.index == index {
				c.arguments.WriteString(arguments)
				return
			}
		}
		return
	}
	s.flushProse()
	if s.heard != nil {
		s.heard("")
	}
	if s.called != nil {
		s.called(name)
	}
	c := &streamedCall{index: index, name: name}
	c.arguments.WriteString(arguments)
	s.calls = append(s.calls, c)
}

func (s *answerStream) say(text string) {
	if text != "" {
		s.flushCalls()
		s.prose.WriteString(text)
		if s.heard != nil {
			s.heard(text)
		}
	}
}

func (s *answerStream) flushProse() {
	if s.prose.Len() > 0 {
		s.done.WriteString(agentcontent.Clean(s.prose.String()) + "\n")
		s.prose.Reset()
	}
}

func (s *answerStream) flushCalls() {
	for _, c := range s.calls {
		s.done.WriteString(toolCallText(c.name, c.arguments.String()) + "\n")
	}
	s.calls = nil
}

// text is the whole answer. When the stream was cut, what was still arriving
// ends at its last word: half a secret would not be recognized.
func (s *answerStream) text(cut bool) string {
	if cut {
		trimLastWord(&s.prose)
		if n := len(s.calls); n > 0 {
			trimLastWord(&s.calls[n-1].arguments)
		}
	}
	s.flushProse()
	s.flushCalls()
	return strings.TrimSpace(s.done.String())
}

func trimLastWord(b *strings.Builder) {
	text := b.String()
	b.Reset()
	b.WriteString(text[:strings.LastIndexAny(text, agentcontent.WordEnds)+1])
}

// add takes one stream event of the Anthropic, Responses, chat or Gemini
// format. Reasoning is left out.
func (s *answerStream) add(payload []byte) {
	var event struct {
		Type         string          `json:"type"`
		Index        int             `json:"index"`
		ContentBlock map[string]any  `json:"content_block"`
		Item         map[string]any  `json:"item"`
		Delta        json.RawMessage `json:"delta"`
		Response     json.RawMessage `json:"response"`
		Choices      []streamChoice  `json:"choices"`
		Candidates   []struct {
			Content struct {
				Parts []map[string]any `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return
	}
	switch {
	case event.Type == "content_block_start":
		if name, _ := event.ContentBlock["name"].(string); name != "" {
			s.call(event.Index, name, "")
		}
	case event.Type == "content_block_delta":
		var delta struct {
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
		}
		if json.Unmarshal(event.Delta, &delta) == nil {
			s.say(delta.Text)
			s.call(event.Index, "", delta.PartialJSON)
		}
	case event.Type == "error":
		s.fail(payload)
	case event.Type == "response.failed":
		s.fail(event.Response)
	case event.Type == "response.output_text.delta", event.Type == "response.refusal.delta":
		var delta string
		if json.Unmarshal(event.Delta, &delta) == nil {
			s.say(delta)
		}
	case event.Type == "response.output_item.done":
		if name, arguments, ok := toolCall(event.Item); ok {
			s.call(event.Index, name, arguments)
		}
	case strings.HasPrefix(event.Type, "response."):
		// The other events repeat the text, or carry reasoning.
	case len(event.Choices) > 0:
		for _, choice := range event.Choices {
			choice.addTo(s)
		}
	case len(event.Candidates) > 0:
		for _, candidate := range event.Candidates {
			for _, part := range candidate.Content.Parts {
				s.geminiPart(part)
			}
		}
	default:
		var text strings.Builder
		appendOutputText(&text, payload)
		s.say(text.String())
	}
}

func (s *answerStream) fail(payload []byte) {
	s.flushProse()
	s.flushCalls()
	s.done.WriteString(answerError(payload) + "\n")
}

func (s *answerStream) geminiPart(part map[string]any) {
	if thought, _ := part["thought"].(bool); thought {
		return
	}
	if name, arguments, ok := toolCall(part); ok {
		s.call(0, name, arguments)
		return
	}
	text, _ := part["text"].(string)
	s.say(text)
}

type streamChoice struct {
	Text  string `json:"text"`
	Delta struct {
		Content   string `json:"content"`
		Refusal   string `json:"refusal"`
		ToolCalls []struct {
			Index    int `json:"index"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"delta"`
}

func (c streamChoice) addTo(s *answerStream) {
	s.say(c.Text + c.Delta.Content + c.Delta.Refusal)
	for _, call := range c.Delta.ToolCalls {
		s.call(call.Index, call.Function.Name, call.Function.Arguments)
	}
}
