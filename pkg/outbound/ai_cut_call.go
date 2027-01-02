package outbound

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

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
	// letters, symbols and the rest are the bytes of text and tool calls that
	// are English letters and spaces, other ASCII, accented Latin letters,
	// Cyrillic, Indic to Chinese scripts with typographic marks, and anything
	// else: they have different numbers of bytes a token.
	letters, symbols, accented, cyrillic, asian, wide int64
	// pieces counts the stream events they came in: some providers send one
	// token in each. tools counts the tool calls.
	pieces, tools int64
	// thought marks an answer with thinking, which streams hide or summarize.
	thought bool
	// hidden marks an answer whose stream leaves out more than output: tools
	// the provider runs, whose results it bills as input and may charge a fee
	// for, audio, and events too large to read.
	hidden bool
	// toolOpen marks a tool call still being written. Claude sends a call's
	// arguments only once whole values are generated.
	toolOpen bool
	// final marks an Anthropic stream that reported its final usage.
	final bool
	// ended marks a stream read to its end, and failed one the provider ended
	// with an error.
	ended, failed bool
}

// add counts one stream event's text, tool names and arguments.
func (a *aiAnswerSeen) add(texts ...string) {
	before := a.bytes()
	for _, text := range texts {
		for _, r := range text {
			switch size := int64(utf8.RuneLen(r)); {
			case r == ' ' || (r|0x20 >= 'a' && r|0x20 <= 'z'):
				a.letters++
			case r < utf8.RuneSelf:
				a.symbols++
			case (r >= 0xC0 && r < 0x250) || (r >= 0x1E00 && r < 0x1F00):
				a.accented += size
			case r >= 0x400 && r < 0x530:
				a.cyrillic += size
			case r >= 0x800 && r < 0xAC00:
				a.asian += size
			default:
				a.wide += size
			}
		}
	}
	if a.bytes() > before {
		a.pieces++
	}
}

func (a *aiAnswerSeen) bytes() int64 { return a.letters + a.symbols + a.nonASCII() }

func (a *aiAnswerSeen) nonASCII() int64 { return a.accented + a.cyrillic + a.asian + a.wide }

// outputTokens estimates the tokens of the answer received. Models that are
// not OpenAI's use Claude's numbers, which are higher.
func (a *aiAnswerSeen) outputTokens(openAI bool) int64 {
	if openAI {
		return max(tokensOfBytes(a.letters, api.OutboundAIAnswerLetterBytesPer100Tokens)+
			tokensOfBytes(a.symbols, api.OutboundAIAnswerSymbolBytesPer100Tokens)+
			tokensOfBytes(a.nonASCII(), api.OutboundAIAnswerWideBytesPer100Tokens), a.pieces)
	}
	letterRate := api.OutboundAIClaudeAnswerLetterBytesPer100Tokens
	if a.accented*api.OutboundAIClaudeAnswerAccentShare >= a.letters {
		letterRate = api.OutboundAIClaudeAnswerAccentedLetterBytesPer100Tokens
	}
	return max(tokensOfBytes(a.letters, letterRate)+
		tokensOfBytes(a.symbols, api.OutboundAIClaudeAnswerSymbolBytesPer100Tokens)+
		tokensOfBytes(a.cyrillic, api.OutboundAIClaudeAnswerCyrillicBytesPer100Tokens)+
		tokensOfBytes(a.asian, api.OutboundAIClaudeAnswerAsianBytesPer100Tokens)+
		tokensOfBytes(a.accented+a.wide, api.OutboundAIClaudeAnswerWideBytesPer100Tokens)+
		a.tools*api.OutboundAIClaudeAnswerTokensPerToolCall, a.pieces)
}

func tokensOfBytes(n, per100Tokens int64) int64 {
	return (n*100 + per100Tokens - 1) / per100Tokens
}

// openAIModelFamilies are the names OpenAI's own models start with. An
// OpenAI-compatible API can serve any model.
var openAIModelFamilies = []string{"gpt-", "chatgpt-", "codex-", "o1", "o3", "o4"}

func isOpenAIModel(model string) bool {
	model = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(model), "openai/"), "ft:")
	for _, prefix := range openAIModelFamilies {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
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
			a.add(block.Name, block.Text)
		case "thinking", "redacted_thinking":
			a.thought = true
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
		a.add(start.ToolUse.Name)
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
	a.thought = a.thought || len(delta.Reasoning) > 0
}

func (a *aiAnswerSeen) noteResponses(envelope *aiEnvelope) {
	switch envelope.Type {
	case "response.output_item.added":
		var item aiToolItem
		_ = json.Unmarshal(envelope.Item, &item)
		switch item.Type {
		case "message":
		case "function_call", "custom_tool_call":
			a.toolOpen = true
			a.tools++
		case "reasoning":
			a.thought = true
		default:
			a.hidden = true
		}
	case "response.output_item.done":
		a.toolOpen = false
	case "response.output_text.delta", "response.refusal.delta",
		"response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		a.add(jsonString(envelope.Delta))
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
		texts := []string{choice.Text, choice.Delta.Content, choice.Delta.Refusal,
			choice.Delta.Function.Name, choice.Delta.Function.Arguments}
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
// settles at and how that was estimated, or no estimate when the usage read is final or nothing better than
// the reservation is known. The input is the provider's count when it sent
// one, and the output is never estimated above the reservation's. Output the
// stream does not show counts in full, or for Claude as what its time allows.
func (o *aiUsageObserver) cutAIUsage(settlement aiSettlement, usage AIUsage) (AIUsage, string) {
	a, reserve := &o.answer, settlement.reserve.estimate
	if !settlement.billable || settlement.media != aiMediaNone || settlement.status < 200 || settlement.status > 299 ||
		!o.streams() || reserve.OutputTokens <= 0 || a.final {
		return usage, ""
	}
	switch {
	case o.raw.seen && !anthropicStream(o.format):
		return usage, "" // Counts sent along the way are running totals.
	case !o.raw.seen && a.ended && !a.failed:
		return usage, "" // A whole answer without usage (ADR-996).
	}
	model := o.model
	if model == "" {
		model = settlement.requestModel
	}
	openAI := o.format == aiFormatOpenAI && isOpenAIModel(model)
	hidden := a.hidden || a.thought || (a.toolOpen && !openAI) || settlement.outlivesCaller || (o.format == aiFormatOpenAI && !o.responsesStream && chatModelMayThink(o.model))
	if hidden || (a.bytes() == 0 && (!a.failed || !o.readsText())) {
		if generated, ok := o.claudeGenerated(settlement, model); ok {
			if !o.raw.seen {
				usage.InputTokens = reserve.InputTokens
			}
			usage.WebSearches = max(usage.WebSearches, reserve.WebSearches)
			usage.OutputTokens = max(usage.OutputTokens, min(max(generated, a.outputTokens(openAI)), reserve.OutputTokens))
			return usage, api.OutboundAIEstimateRunTime
		}
		if !o.raw.seen {
			return usage, ""
		}
		usage.OutputTokens = max(usage.OutputTokens, reserve.OutputTokens)
		usage.WebSearches = max(usage.WebSearches, reserve.WebSearches)
		return usage, api.OutboundAIEstimateReservedMaximum
	}
	if !o.raw.seen {
		usage.InputTokens = reserve.InputTokens
	}
	if o.chatSearch {
		usage.WebSearches = max(usage.WebSearches, reserve.WebSearches, 1) // It searches before it answers.
	}
	usage.OutputTokens = max(usage.OutputTokens, min(a.outputTokens(openAI), reserve.OutputTokens))
	return usage, api.OutboundAIEstimateReceivedText
}

// claudeGenerated is the most output a Claude call can have generated by now,
// whatever its stream shows of it, or false when the call's time does not
// bound what it costs. Parallel answers each generate at full speed.
func (o *aiUsageObserver) claudeGenerated(settlement aiSettlement, model string) (int64, bool) {
	if o.answer.hidden || settlement.outlivesCaller || settlement.started.IsZero() || !strings.Contains(strings.ToLower(model), "claude") {
		return 0, false
	}
	tools := settlement.reserve.estimate
	if o.format == aiFormatOpenAI && !o.responsesStream && tools.WebSearches+tools.FileSearches+tools.CodeSessionGB > 0 {
		return 0, false // Chat Completions streams do not show that a provider tool ran.
	}
	ran := max(o.now().Sub(settlement.started), time.Second) // Also covers a clock that stepped back.
	return int64(ran/time.Millisecond) * api.OutboundAIClaudeMaxTokensPerSecond / 1000 * max(settlement.choices, 1), true
}
