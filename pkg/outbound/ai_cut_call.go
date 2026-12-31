package outbound

import (
	"bytes"
	"encoding/json"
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
	// bytes is the generated text and tool arguments, and pieces the stream
	// events they came in: some providers send one token in each.
	bytes, pieces int64
	// hidden marks an answer whose stream does not show everything billed:
	// thinking, which is hidden or summarized, tools the provider runs, whose
	// results it bills as input, and audio.
	hidden bool
	// final marks an Anthropic stream that reported its final usage.
	final bool
	// ended marks a stream read to its end, and failed one the provider ended
	// with an error.
	ended, failed bool
}

func (a *aiAnswerSeen) add(texts ...string) {
	var n int64
	for _, text := range texts {
		n += int64(len(text))
	}
	if n > 0 {
		a.bytes += n
		a.pieces++
	}
}

// outputTokens estimates the tokens of the answer received.
func (a *aiAnswerSeen) outputTokens() int64 {
	return max((a.bytes+api.OutboundAIAnswerBytesPerToken-1)/api.OutboundAIAnswerBytesPerToken, a.pieces)
}

// anthropicStream reports a format whose stream can carry Anthropic events.
func anthropicStream(format aiWireFormat) bool {
	return format == aiFormatAnthropic || format == aiFormatBedrockInvoke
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
			a.add(block.Name, block.Text)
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
	case "message_delta":
		a.final = a.final || envelope.Usage != nil
	}
	a.final = a.final || envelope.Metrics != nil
}

func (a *aiAnswerSeen) noteConverse(envelope *aiEnvelope) {
	if len(envelope.Delta) == 0 {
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
	switch kind := envelope.Type; {
	case kind == "response.output_item.added":
		var item aiToolItem
		_ = json.Unmarshal(envelope.Item, &item)
		switch item.Type {
		case "message", "function_call", "custom_tool_call":
		default:
			a.hidden = true
		}
	case kind == "response.output_text.delta", kind == "response.refusal.delta",
		kind == "response.function_call_arguments.delta", kind == "response.custom_tool_call_input.delta":
		var text string
		_ = json.Unmarshal(envelope.Delta, &text)
		a.add(text)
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
			Content string          `json:"content"`
			Refusal string          `json:"refusal"`
			Audio   json.RawMessage `json:"audio"`
		} `json:"delta"`
	}
	_ = json.Unmarshal(envelope.Choices, &choices)
	for _, choice := range choices {
		texts := []string{choice.Text, choice.Delta.Content, choice.Delta.Refusal}
		for _, call := range choice.Delta.ToolCalls {
			texts = append(texts, call.Function.Name, call.Function.Arguments)
		}
		a.add(texts...)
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
		(o.mode != aiBodyEventStream && o.mode != aiBodyAWSEventStream) || reserve.OutputTokens <= 0 || a.final {
		return usage, false
	}
	switch {
	case o.raw.seen && !anthropicStream(o.format):
		return usage, false // Counts sent along the way are running totals.
	case !o.raw.seen && a.ended && !a.failed:
		return usage, false // A whole answer without usage (ADR-996).
	}
	hidden := a.hidden || (o.format == aiFormatOpenAI && !o.responsesStream && chatModelMayThink(o.model))
	if hidden || (a.bytes == 0 && !a.failed) {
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
	usage.OutputTokens = max(usage.OutputTokens, min(a.outputTokens(), reserve.OutputTokens))
	return usage, true
}
