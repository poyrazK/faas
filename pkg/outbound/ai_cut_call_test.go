package outbound

// adr: 20261231150000 — a streamed call that ends before its final usage
// settles at an estimate of the answer it received, or at its reservation
// when the answer does not show everything billed.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const cutText = "word word word word word word " // 30 letters: 10 of Claude's tokens, 6 of OpenAI's

func cutEvents(events ...string) string {
	return "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
}

func repeatEvent(event string, n int) string { return strings.Repeat(cutEvents(event), n) }

// Cut by the caller, through the whole handler.
func TestCutAIStreamSettlesAtTheAnswerReceived(t *testing.T) {
	start := cutEvents(`{"type":"message_start","message":{"model":"claude-opus-5-6","usage":{"input_tokens":25,"cache_read_input_tokens":100,"output_tokens":1}}}`)
	claude := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + cutText + `"}}`
	chat := func(model string) string {
		return `{"model":"` + model + `","choices":[{"index":0,"delta":{"content":"` + cutText + `"}}],"usage":null}`
	}
	const overTime = -1 // what the call's time allows, here its first second
	for _, tc := range []struct {
		name, provider, path, model, body, stream string
		input, output                             int64 // input 0: the estimate from the request
	}{
		{"Claude", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", `"max_tokens":32000`,
			start + repeatEvent(claude, 50), 125, 500},
		{"Claude past its ceiling", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", `"max_tokens":300`,
			start + repeatEvent(claude, 50), 125, 300},
		{"Claude that thought", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", `"max_tokens":32000`,
			start + cutEvents(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`) + repeatEvent(claude, 50), 125, overTime},
		{"Claude before any text", api.OutboundAIProviderAnthropic, "/v1/messages", "claude-opus-5-6", `"max_tokens":32000`,
			start, 125, overTime},
		{"gpt-4o", api.OutboundAIProviderOpenAI, "/v1/chat/completions", "gpt-4o", `"n":1`,
			repeatEvent(chat("gpt-4o"), 50), 0, 300},
		{"a background response", api.OutboundAIProviderOpenAI, "/v1/responses", "gpt-4o", `"background":true,"max_output_tokens":9000`,
			repeatEvent(`{"type":"response.output_text.delta","delta":"`+cutText+`"}`, 50), 0, 9000},
		{"a response", api.OutboundAIProviderOpenAI, "/v1/responses", "gpt-4o", `"max_output_tokens":9000`,
			repeatEvent(`{"type":"response.output_text.delta","delta":"`+cutText+`"}`, 50), 0, 300},
		{"a model that may think", api.OutboundAIProviderOpenAI, "/v1/chat/completions", "gpt-5", `"max_completion_tokens":9000`,
			repeatEvent(chat("gpt-5"), 50), 0, 9000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.stream)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(20 * time.Second):
				}
			}))
			defer upstream.Close()
			handler, backend := aiPolicyHandler(t, upstream, tc.provider, nil)
			gateway := httptest.NewServer(handler)
			defer gateway.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+"/i/integration-1"+tc.path,
				strings.NewReader(`{"model":"`+tc.model+`",`+tc.body+`,"stream":true,"messages":[]}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(TokenHeader, "token")
			req.Header.Set(AppHeader, "app-1")
			resp, err := gateway.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(resp.Body, make([]byte, len(tc.stream))); err != nil {
				t.Fatalf("read the stream: %v", err)
			}
			cancel() // The caller leaves.
			_ = resp.Body.Close()
			var got AIUsageTotals
			for deadline := time.Now().Add(10 * time.Second); got.Requests == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				got, _ = backend.AIUsageRollup("integration-1", "app-1", tc.model)
			}
			if tc.output == overTime && got.OutputTokens >= api.OutboundAIClaudeMaxTokensPerSecond && got.OutputTokens < 16000 {
				tc.output = got.OutputTokens
			}
			if got.Requests != 1 || got.UsageUnknownRequests != 1 || got.OutputTokens != tc.output || got.CostMillicents <= 0 {
				t.Fatalf("settled at %+v, want %d output tokens and a cost", got, tc.output)
			}
			if tc.input > 0 && got.InputTokens != tc.input || got.InputTokens == 0 {
				t.Fatalf("settled at %d input tokens, want %d", got.InputTokens, tc.input)
			}
		})
	}
}

func TestCutAIUsage(t *testing.T) {
	const reserved = 5000
	awsChunk := func(events ...string) []string {
		var out []string
		for _, event := range events {
			out = append(out, `{"bytes":"`+base64.StdEncoding.EncodeToString([]byte(event))+`"}`)
		}
		return out
	}
	claudeStart := `{"type":"message_start","message":{"model":"claude","usage":{"input_tokens":7,"output_tokens":1}}}`
	claudeText := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + cutText + `"}}`
	responsesText := `{"type":"response.output_text.delta","delta":"` + cutText + `"}`
	responsesTool := `{"type":"response.output_item.added","item":{"type":"function_call","name":"run"}}`
	responsesArgs := `{"type":"response.function_call_arguments.delta","delta":"` + cutText + `"}`
	claudeResponse := `{"type":"response.created","response":{"model":"anthropic/claude-opus-5-6"}}`
	for _, tc := range []struct {
		name   string
		format aiWireFormat
		events []string
		ended  bool
		output int64 // -1: not estimated here
	}{
		{"Claude finished", aiFormatAnthropic, []string{claudeStart, claudeText, `{"type":"message_delta","delta":{},"usage":{"output_tokens":9}}`}, false, -1},
		{"Claude tool call", aiFormatAnthropic, []string{claudeStart, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"run"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"` + cutText + `"}}`,
			`{"type":"content_block_stop","index":0}`}, false, 111},
		{"Claude still writing a tool call", aiFormatAnthropic, []string{claudeStart, claudeText,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t","name":"write_file"}}`}, false, reserved},
		{"Bedrock converse tool call", aiFormatBedrockConverse, []string{`{"contentBlockIndex":0,"start":{"toolUse":{"toolUseId":"t","name":"run"}}}`,
			`{"contentBlockIndex":0,"delta":{"toolUse":{"input":"` + cutText + `"}}}`, `{"contentBlockIndex":0}`}, false, 111},
		{"Bedrock converse still writing a tool call", aiFormatBedrockConverse, []string{`{"contentBlockIndex":0,"start":{"toolUse":{"toolUseId":"t","name":"run"}}}`}, false, -1},
		{"Bedrock invoke exception at once", aiFormatBedrockInvoke, append(awsChunk(claudeStart), "exception"), true, 1},
		{"Bedrock converse exception", aiFormatBedrockConverse, []string{`{"contentBlockIndex":0,"delta":{"text":"` + cutText + `"}}`, "exception"}, true, 10},
		{"another Bedrock model's exception", aiFormatBedrockInvoke, append(awsChunk(`{"generation":"text"}`), "exception"), true, -1},
		{"Responses error", aiFormatOpenAI, []string{responsesText, `{"type":"error","code":"server_error","message":"failed","param":null}`}, true, 10},
		{"older function call, then an error", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[{"delta":{"function_call":{"arguments":"` + cutText + `"}}}]}`, `{"error":{}}`}, true, 6},
		{"Gemini error without usage", aiFormatGemini, []string{`{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, `{"error":{"code":500}}`}, true, -1},
		{"Claude web search", aiFormatAnthropic, []string{claudeStart, `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","name":"web_search"}}`, claudeText}, false, reserved},
		{"Claude overloaded at once", aiFormatAnthropic, []string{claudeStart, `{"type":"error","error":{"type":"overloaded_error"}}`}, true, 1},
		{"Claude closed without usage", aiFormatAnthropic, []string{claudeStart, claudeText}, true, 10},
		{"Bedrock invoke", aiFormatBedrockInvoke, awsChunk(claudeStart, claudeText, claudeText), false, 20},
		{"Bedrock converse", aiFormatBedrockConverse, []string{`{"contentBlockIndex":0,"delta":{"text":"` + cutText + `"}}`}, false, 10},
		{"Bedrock converse that thought", aiFormatBedrockConverse, []string{`{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"x"}}}`, `{"contentBlockIndex":1,"delta":{"text":"x"}}`}, false, -1},
		{"Responses", aiFormatOpenAI, []string{`{"type":"response.created","response":{"model":"gpt-5","usage":null,"error":null}}`,
			`{"type":"response.output_item.added","item":{"type":"message"}}`, responsesText, responsesText}, false, 12},
		{"Claude behind Responses", aiFormatOpenAI, []string{claudeResponse, responsesText, responsesTool, responsesArgs, `{"type":"response.output_item.done","item":{"type":"function_call"}}`}, false, 120},
		{"Claude behind Responses, still writing a tool call", aiFormatOpenAI, []string{claudeResponse, responsesText, responsesTool}, false, -1},
		{"Responses tool call", aiFormatOpenAI, []string{`{"type":"response.created","response":{"model":"gpt-5"}}`, responsesText, responsesTool, responsesArgs}, false, 12},
		{"digits", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[{"delta":{"content":"123456789012345678901234567890"}}]}`}, false, 20},
		{"Chinese", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[{"delta":{"content":"云平台会根据流量自动"}}]}`}, false, 10},
		{"Responses that thought", aiFormatOpenAI, []string{`{"type":"response.output_item.added","item":{"type":"reasoning"}}`, responsesText}, false, -1},
		{"one token an event", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[{"delta":{"content":"a"}}]}`, `{"model":"gpt-4o","choices":[{"delta":{"content":"b"}}]}`}, false, 2},
		{"whole answer without usage", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[{"delta":{"content":"a"}}]}`, `[DONE]`}, false, -1},
		{"chat error at once", aiFormatOpenAI, []string{`{"model":"gpt-4o","choices":[]}`, `{"error":{"message":"overloaded"}}`}, true, 0},
		{"Gemini running totals", aiFormatGemini, []string{`{"candidates":[],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`}, false, -1},
		{"nothing", aiFormatAnthropic, nil, false, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contentType := "text/event-stream"
			if tc.format == aiFormatBedrockInvoke || tc.format == aiFormatBedrockConverse {
				contentType = awsEventStreamMediaType
			}
			o := newAIUsageObserverFormat(tc.format, contentType, nil)
			for _, event := range tc.events {
				if tc.format == aiFormatBedrockInvoke || tc.format == aiFormatBedrockConverse {
					headers, payload := awsEventStreamStringHeader(":message-type", "event"), event
					if event == "exception" {
						headers, payload = awsEventStreamStringHeader(":message-type", "exception"), `{"message":"throttled"}`
					}
					_, _ = o.Write(encodeAWSEventMessage(headers, []byte(payload)))
					continue
				}
				_, _ = o.Write([]byte(cutEvents(event)))
			}
			o.answer.ended = o.answer.ended || tc.ended
			settlement := aiSettlement{status: http.StatusOK, billable: true,
				reserve: aiReservation{tokens: 1, estimate: AIUsage{InputTokens: 40, OutputTokens: reserved}}}
			usage, estimate := o.cutAIUsage(settlement, o.Finish())
			cut := estimate != ""
			if !cut {
				if tc.output != -1 {
					t.Fatalf("not estimated, want %d output tokens", tc.output)
				}
				return
			}
			if usage.OutputTokens != tc.output || usage.InputTokens == 0 {
				t.Fatalf("estimated %+v, want %d output tokens", usage, tc.output)
			}
		})
	}
}

// A search model has searched by the time it answers.
func TestCutAIUsageKeepsTheSearchFee(t *testing.T) {
	o := newAIUsageObserverFormat(aiFormatOpenAI, "text/event-stream", nil)
	o.chatSearch = true
	_, _ = o.Write([]byte(cutEvents(`{"model":"gpt-4o-search-preview","choices":[{"delta":{"content":"a"}}]}`)))
	usage, estimate := o.cutAIUsage(aiSettlement{status: http.StatusOK, billable: true,
		reserve: aiReservation{estimate: AIUsage{InputTokens: 40, OutputTokens: 5000, WebSearches: 1}}}, o.Finish())
	cut := estimate != ""
	if !cut || usage.OutputTokens != 1 || usage.WebSearches != 1 {
		t.Fatalf("settled at %+v, estimated %v; want one token and one search", usage, cut)
	}
}

// What a Claude stream does not show is bounded by how long the call ran.
func TestCutClaudeCallCostsWhatItsTimeAllows(t *testing.T) {
	start := `{"type":"message_start","message":{"model":"claude-opus-5-6","usage":{"input_tokens":7,"output_tokens":1}}}`
	block := func(kind string) string {
		return `{"type":"content_block_start","index":0,"content_block":{"type":"` + kind + `"}}`
	}
	text := `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"` + strings.Repeat(cutText, 300) + `"}}`
	const reserved = 32000
	for _, tc := range []struct {
		name     string
		model    string
		ran      time.Duration
		outlives bool
		events   []string
		output   int64
	}{
		{"thought", "", 4 * time.Second, false, []string{start, block("thinking")}, 2000},
		{"thought, then wrote more than the time allows", "", 2 * time.Second, false, []string{start, block("thinking"), text}, 3000},
		{"writing a tool call", "", 4 * time.Second, false, []string{start, block("tool_use")}, 2000},
		{"provider tool, whose results are billed as input", "", 4 * time.Second, false, []string{start, block("thinking"), block("server_tool_use")}, reserved},
		{"nothing yet", "", 1500 * time.Millisecond, false, []string{start}, 750},
		{"cut at once", "", 0, false, []string{start}, 500},
		{"clock stepped back", "", -time.Hour, false, []string{start}, 500},
		{"long call", "", time.Hour, false, []string{start, block("thinking")}, reserved},
		{"body not read", "", 4 * time.Second, true, []string{start, block("thinking")}, reserved},
		{"another model on this format", "kimi-k3", 4 * time.Second, false, []string{start, block("thinking")}, reserved},
		{"shown in full", "", 4 * time.Second, false, []string{start, block("text"), strings.Replace(text, strings.Repeat(cutText, 300), cutText, 1)}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
			o := newAIUsageObserverFormat(aiFormatAnthropic, "text/event-stream", func() time.Time { return now })
			for _, event := range tc.events {
				if tc.model != "" {
					event = strings.ReplaceAll(event, "claude-opus-5-6", tc.model)
				}
				_, _ = o.Write([]byte(cutEvents(event)))
			}
			usage, estimate := o.cutAIUsage(aiSettlement{status: http.StatusOK, billable: true, outlivesCaller: tc.outlives, started: now.Add(-tc.ran),
				reserve: aiReservation{estimate: AIUsage{InputTokens: 40, OutputTokens: reserved}}}, o.Finish())
			cut := estimate != ""
			if !cut || usage.OutputTokens != tc.output || usage.InputTokens != 7 {
				t.Fatalf("settled at %+v, estimated %v; want %d output tokens", usage, cut, tc.output)
			}
			want := api.OutboundAIEstimateRunTime
			switch tc.name {
			case "provider tool, whose results are billed as input", "body not read", "another model on this format":
				want = api.OutboundAIEstimateReservedMaximum
			case "shown in full":
				want = api.OutboundAIEstimateReceivedText
			}
			if estimate != want {
				t.Fatalf("estimated by %q, want %q", estimate, want)
			}
		})
	}
}

// Converse reports nothing before its end: the input is the reservation's.
func TestCutConverseClaudeCallCostsWhatItsTimeAllows(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for model, want := range map[string]int64{"us.anthropic.claude-opus-5-6-v1:0": 2000, "amazon.nova-pro-v1:0": -1} {
		o := newAIUsageObserverFormat(aiFormatBedrockConverse, awsEventStreamMediaType, func() time.Time { return now })
		_, _ = o.Write(encodeAWSEventMessage(awsEventStreamStringHeader(":message-type", "event"), []byte(`{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"x"}}}`)))
		usage, estimate := o.cutAIUsage(aiSettlement{status: http.StatusOK, billable: true, requestModel: model, started: now.Add(-4 * time.Second),
			reserve: aiReservation{estimate: AIUsage{InputTokens: 40, OutputTokens: 32000}}}, o.Finish())
		cut := estimate != ""
		if cut != (want >= 0) || (cut && (usage.OutputTokens != want || usage.InputTokens != 40)) {
			t.Fatalf("%s settled at %+v, estimated %v; want %d output tokens", model, usage, cut, want)
		}
	}
}

// An OpenAI-compatible API can serve Claude: several answers run at once, and
// a provider tool has a fee of its own.
func TestCutClaudeBehindOpenAIFormats(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	chat := `{"model":"anthropic/claude-opus-5-6","choices":[{"index":0,"delta":{"content":"a"}}]}`
	item := func(kind string) string {
		return `{"type":"response.output_item.added","item":{"type":"` + kind + `"}}`
	}
	for _, tc := range []struct {
		name    string
		choices int64
		event   string
		search  int64
		output  int64 // -1: the whole reservation, fees included
	}{
		{"one answer", 1, chat, 0, 2000},
		{"answers not counted", 0, chat, 0, 2000},
		{"four answers", 4, chat, 0, 8000},
		{"twenty answers", 20, chat, 0, 32000},
		{"chat that may have searched", 1, chat, 1, -1},
		{"reasoning", 1, item("reasoning"), 1, 2000},
		{"file search", 1, item("file_search_call"), 0, -1},
		{"code interpreter", 1, item("code_interpreter_call"), 0, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newAIUsageObserverFormat(aiFormatOpenAI, "text/event-stream", func() time.Time { return now })
			_, _ = o.Write([]byte(cutEvents(tc.event)))
			usage, estimate := o.cutAIUsage(aiSettlement{status: http.StatusOK, billable: true, requestModel: "anthropic/claude-opus-5-6",
				started: now.Add(-4 * time.Second), choices: tc.choices,
				reserve: aiReservation{estimate: AIUsage{InputTokens: 40, OutputTokens: 32000, WebSearches: tc.search}}}, o.Finish())
			cut := estimate != ""
			if cut != (tc.output >= 0) || (cut && (usage.OutputTokens != tc.output || usage.InputTokens != 40)) {
				t.Fatalf("settled at %+v, estimated %v; want %d output tokens", usage, cut, tc.output)
			}
		})
	}
}

// A provider can end its stream cleanly because the call was cut; the answer
// is still a cut one.
func TestObservedBodyCleanEndAfterACut(t *testing.T) {
	cutCall, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name  string
		call  context.Context
		ended bool
	}{{"whole answer", t.Context(), true}, {"cut call", cutCall, false}, {"no provider request", nil, true}} {
		t.Run(tc.name, func(t *testing.T) {
			o := newAIUsageObserverFormat(aiFormatOpenAI, "text/event-stream", nil)
			_, err := io.ReadAll(&observedBody{ReadCloser: io.NopCloser(strings.NewReader(cutEvents(`{"model":"gpt-4o","choices":[{"delta":{"content":"a"}}]}`))), observer: o, call: tc.call})
			if err != nil || o.answer.ended != tc.ended || o.answer.bytes() != 1 {
				t.Fatalf("ended %v with %d bytes, %v; want ended %v", o.answer.ended, o.answer.bytes(), err, tc.ended)
			}
		})
	}
}

// The texts are Claude's own, and their counts come from Anthropic's token
// counter, which counts them alike for Haiku 5.5, Sonnet 5.6 and Opus 5.6.
func TestClaudeEstimateByLanguage(t *testing.T) {
	raw, err := os.ReadFile("testdata/claude_token_counts.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples []struct {
		Language, Text string
		Tokens         int64
	}
	if err := json.Unmarshal(raw, &samples); err != nil || len(samples) == 0 {
		t.Fatalf("%d samples, %v", len(samples), err)
	}
	for _, sample := range samples {
		t.Run(sample.Language, func(t *testing.T) {
			var seen aiAnswerSeen
			seen.add(sample.Text)
			if seen.bytes() != int64(len(sample.Text)) {
				t.Fatalf("counted %d of %d bytes", seen.bytes(), len(sample.Text))
			}
			if got := seen.outputTokens(false); got*100 < sample.Tokens*85 || got*100 > sample.Tokens*125 {
				t.Fatalf("estimated %d tokens, counted %d", got, sample.Tokens)
			}
		})
	}
}
