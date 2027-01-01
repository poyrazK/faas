package outbound

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Streamed calls that end before the provider reported their final usage
// (ADR-20261231150000): the caller left, a deadline or a drain cut them, or
// the provider broke off. Most providers report usage at the end only, and
// Anthropic starts with a placeholder output count. Such a call settles at an
// estimate of the answer it received, or at its reservation when the answer
// says too little about what was generated.

// aiAnswerSeen is how much of a streamed answer arrived.
type aiAnswerSeen struct {
	// text and args are the bytes of generated text and of tool names and
	// arguments, and pieces the stream events they came in: some providers
	// send one token in each.
	text, args, pieces int64
	// tools counts Claude's tool calls.
	tools int64
	// hidden marks an answer whose stream does not show everything billed:
	// thinking, which is hidden or summarized, tools the provider runs, whose
	// results it bills as input, and audio.
	hidden bool
	// toolOpen marks a tool call still being written on Claude's streams,
	// which send a call's arguments only once whole values are generated.
	toolOpen bool
	// final marks an Anthropic stream that reported its final usage.
	final bool
	// ended marks a stream read to its end, and failed one the provider ended
	// with an error.
	ended, failed bool
}

// add counts one stream event's text, and its tool names and arguments.
func (a *aiAnswerSeen) add(text string, args ...string) {
	before := a.text + a.args
	a.text += int64(len(text))
	for _, arg := range args {
		a.args += int64(len(arg))
	}
	if a.text+a.args > before {
		a.pieces++
	}
}

// outputTokens estimates the tokens of the answer received. Every format but
// OpenAI's uses Claude's numbers, which are higher.
func (a *aiAnswerSeen) outputTokens(format aiWireFormat) int64 {
	if format == aiFormatOpenAI {
		return max(tokensOfBytes(a.text, api.OutboundAIAnswerTextBytesPer100Tokens)+
			tokensOfBytes(a.args, api.OutboundAIAnswerToolBytesPer100Tokens), a.pieces)
	}
	return max(tokensOfBytes(a.text, api.OutboundAIClaudeAnswerTextBytesPer100Tokens)+
		tokensOfBytes(a.args, api.OutboundAIClaudeAnswerToolBytesPer100Tokens)+
		a.tools*api.OutboundAIClaudeAnswerTokensPerToolCall, a.pieces)
}

func tokensOfBytes(n, per100Tokens int64) int64 {
	return (n*100 + per100Tokens - 1) / per100Tokens
}

// anthropicStream reports a format whose stream can carry Anthropic events.
func anthropicStream(format aiWireFormat) bool {
	return format == aiFormatAnthropic || format == aiFormatBedrockInvoke
}

// readsText reports whether note counts the text of the stream's events, so
// that no text counted means none arrived.
func (o *aiUsageObserver) readsText() bool {
	switch o.format {
	case aiFormatOpenAI, aiFormatAnthropic, aiFormatBedrockConverse:
		return true
	case aiFormatBedrockInvoke:
		return o.raw.seen // Anthropic's events; other models have their own.
	}
	return false
}

// noteMalformed reads an event whose envelope did not parse: an OpenAI
// Responses error has a string where Anthropic has its message object. The
// fields after it still parsed.
func (o *aiUsageObserver) noteMalformed(err error, envelope *aiEnvelope) {
	var wrongType *json.UnmarshalTypeError
	if o.streams() && errors.As(err, &wrongType) {
		o.answer.note(o.format, envelope)
	}
}

func (o *aiUsageObserver) streams() bool {
	return o.mode == aiBodyEventStream || o.mode == aiBodyAWSEventStream
}

// noteAWSMessage marks a Bedrock stream its provider ended with an exception
// or error message.
func (o *aiUsageObserver) noteAWSMessage(messageType, _ string, _ []byte) {
	if messageType == "exception" || messageType == "error" {
		o.answer.failed = true
	}
}

// note reads one stream event. Fields keep what parsed when one has an
// unexpected type, so parse errors are ignored.
func (a *aiAnswerSeen) note(format aiWireFormat, envelope *aiEnvelope) {
	if envelope.Type == "error" || envelope.Type == "response.failed" || (len(envelope.Error) > 0 && !bytes.Equal(envelope.Error, []byte("null"))) {
		a.failed = true
	}
	switch {
	case anthropicStream(format):
		a.noteAnthropic(envelope)
	case format == aiFormatBedrockConverse:
		a.noteConverse(envelope)
	case format == aiFormatOpenAI && strings.HasPrefix(envelope.Type, "response."):
		a.noteResponses(envelope)
	case format == aiFormatOpenAI:
		a.noteChat(envelope)
	}
}

func (a *aiAnswerSeen) noteAnthropic(envelope *aiEnvelope) {
	switch envelope.Type {
	case "content_block_start":
		var block struct {
			Type string `json:"type"`
			Name string `json:"name"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(envelope.ContentBlock, &block)
		switch block.Type {
		case "text", "tool_use":
			a.toolOpen = block.Type == "tool_use"
			if a.toolOpen {
				a.tools++
			}
			a.add(block.Text, block.Name)
		default:
			a.hidden = true
		}
	case "content_block_delta":
		var delta struct {
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
		}
		_ = json.Unmarshal(envelope.Delta, &delta)
		a.add(delta.Text, delta.PartialJSON)
	case "content_block_stop":
		a.toolOpen = false
	case "message_delta":
		a.final = a.final || envelope.Usage != nil
	}
	a.final = a.final || envelope.Metrics != nil
}

func (a *aiAnswerSeen) noteConverse(envelope *aiEnvelope) {
	if len(envelope.Start) > 0 {
		var start struct {
			ToolUse struct {
				Name string `json:"name"`
			} `json:"toolUse"`
		}
		_ = json.Unmarshal(envelope.Start, &start)
		a.toolOpen = start.ToolUse.Name != ""
		if a.toolOpen {
			a.tools++
		}
		a.add("", start.ToolUse.Name)
		return
	}
	if len(envelope.Delta) == 0 {
		a.toolOpen = false // A block or the message stopped.
		return
	}
	var delta struct {
		Text    string `json:"text"`
		ToolUse struct {
			Input string `json:"input"`
		} `json:"toolUse"`
		Reasoning json.RawMessage `json:"reasoningContent"`
	}
	_ = json.Unmarshal(envelope.Delta, &delta)
	a.add(delta.Text, delta.ToolUse.Input)
	a.hidden = a.hidden || len(delta.Reasoning) > 0
}

func (a *aiAnswerSeen) noteResponses(envelope *aiEnvelope) {
	switch envelope.Type {
	case "response.output_item.added":
		var item aiToolItem
		_ = json.Unmarshal(envelope.Item, &item)
		switch item.Type {
		case "message", "function_call", "custom_tool_call":
		default:
			a.hidden = true
		}
	case "response.output_text.delta", "response.refusal.delta":
		a.add(jsonString(envelope.Delta))
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		a.add("", jsonString(envelope.Delta))
	}
}

func (a *aiAnswerSeen) noteChat(envelope *aiEnvelope) {
	if len(envelope.Choices) == 0 {
		return
	}
	var choices []struct {
		Text  string `json:"text"`
		Delta struct {
			chatToolHolder
			Content string `json:"content"`
			Refusal string `json:"refusal"`
			// Function is the older form of a tool call.
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function_call"`
			Audio json.RawMessage `json:"audio"`
		} `json:"delta"`
	}
	_ = json.Unmarshal(envelope.Choices, &choices)
	for _, choice := range choices {
		args := []string{choice.Delta.Function.Name, choice.Delta.Function.Arguments}
		for _, call := range choice.Delta.ToolCalls {
			args = append(args, call.Function.Name, call.Function.Arguments)
		}
		a.add(choice.Text+choice.Delta.Content+choice.Delta.Refusal, args...)
		a.hidden = a.hidden || len(choice.Delta.Audio) > 0 && !bytes.Equal(choice.Delta.Audio, []byte("null"))
	}
}

// chatModelsWithoutThinking are the OpenAI model families that never think
// before they answer. A Chat Completions stream does not say that a model
// did, so a cut call to any other model settles at its reservation.
var chatModelsWithoutThinking = []string{"gpt-4", "gpt-3.5", "chatgpt-4o"}

func chatModelMayThink(model string) bool {
	model = strings.TrimPrefix(strings.ToLower(model), "ft:")
	for _, prefix := range chatModelsWithoutThinking {
		if strings.HasPrefix(model, prefix) {
			return false
		}
	}
	return true
}

// cutAIUsage is what a streamed call that ended before its final usage
// settles at, or false when the usage read is final or nothing better than
// the reservation is known. The input is the provider's count when it sent
// one, and the output is never estimated above the reservation's.
func (o *aiUsageObserver) cutAIUsage(settlement aiSettlement, usage AIUsage) (AIUsage, bool) {
	a, reserve := &o.answer, settlement.reserve.estimate
	if !settlement.billable || settlement.media != aiMediaNone || settlement.status < 200 || settlement.status > 299 ||
		!o.streams() || reserve.OutputTokens <= 0 || a.final {
		return usage, false
	}
	switch {
	case o.raw.seen && !anthropicStream(o.format):
		return usage, false // Counts sent along the way are running totals.
	case !o.raw.seen && a.ended && !a.failed:
		return usage, false // A whole answer without usage (ADR-996).
	}
	hidden := a.hidden || a.toolOpen || settlement.outlivesCaller || (o.format == aiFormatOpenAI && !o.responsesStream && chatModelMayThink(o.model))
	if hidden || (a.text+a.args == 0 && (!a.failed || !o.readsText())) {
		if !o.raw.seen {
			return usage, false
		}
		usage.OutputTokens = max(usage.OutputTokens, reserve.OutputTokens)
		usage.WebSearches = max(usage.WebSearches, reserve.WebSearches)
		return usage, true
	}
	if !o.raw.seen {
		usage.InputTokens = reserve.InputTokens
	}
	if o.chatSearch {
		usage.WebSearches = max(usage.WebSearches, reserve.WebSearches, 1) // It searches before it answers.
	}
	usage.OutputTokens = max(usage.OutputTokens, min(a.outputTokens(o.format), reserve.OutputTokens))
	return usage, true
}
