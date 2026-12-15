package outbound

// Provider settlement: a whole provider response, as each provider documents
// it (every usage field they send, streamed and not), goes through the
// gateway end to end, and the usage and cost it settles must equal the bill
// the provider's own rules give. The expected bill is worked out here from
// the provider's billing rule, not from the gateway's normalization, so a
// change in how the gateway reads or prices usage cannot pass silently.
// Prod had no successful call against a real provider before release
// (AI gateway assessment 2026-11-28).

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// providerBill is what a provider bills a call by its own rules.
type providerBill struct {
	uncachedInput, cachedInput, cacheWrite5m, cacheWrite1h, output int64
}

// Test prices, millicents per million tokens.
const (
	settleInput        = 300_000
	settleCachedInput  = 30_000
	settleCacheWrite   = 375_000
	settleCacheWrite1h = 600_000
	settleOutput       = 1_500_000
)

// millicents prices a bill in whole millicents. The first call of a caller
// and model's day settles at that, its remainder kept for the next
// (ADR-20261207081550).
func (b providerBill) millicents() int64 {
	total := b.uncachedInput*settleInput + b.cachedInput*settleCachedInput + b.cacheWrite5m*settleCacheWrite +
		b.cacheWrite1h*settleCacheWrite1h + b.output*settleOutput
	return total / 1_000_000
}

func TestProviderResponsesSettleAtTheProvidersBill(t *testing.T) {
	cached, write, write1h := int64(settleCachedInput), int64(settleCacheWrite), int64(settleCacheWrite1h)
	prices := ResolveAIPrices([]api.OutboundAIPriceEntry{
		{ModelPrefix: "gpt-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached, OutputMillicentsPerMTok: settleOutput},
		{ModelPrefix: "claude-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached,
			CacheWriteMillicentsPerMTok: &write, CacheWrite1hMillicentsPerMTok: &write1h, OutputMillicentsPerMTok: settleOutput},
		{ModelPrefix: "gemini-settle", InputMillicentsPerMTok: settleInput, CachedInputMillicentsPerMTok: &cached, OutputMillicentsPerMTok: settleOutput},
	})
	for _, tc := range []struct {
		name, provider, fixture, path, body string
		// model is the model the response names, which the usage is kept under.
		model string
		// input and output are the tokens the gateway records: every input
		// token the provider counted, cached or not, and every output token.
		input, output int64
		bill          providerBill
	}{
		{
			// OpenAI: prompt_tokens includes cached_tokens, billed at the
			// cached rate; completion_tokens includes reasoning_tokens.
			name: "openai chat completion", model: "gpt-settle-2026-01-01", provider: api.OutboundAIProviderOpenAI, fixture: "openai_chat.json",
			path: "/v1/chat/completions", body: `{"model":"gpt-settle-2026-01-01","max_tokens":1000,"messages":[{"role":"user","content":"Capital of France?"}]}`,
			input: 1200, output: 350, bill: providerBill{uncachedInput: 176, cachedInput: 1024, output: 350},
		},
		{
			name: "openai chat stream", model: "gpt-settle-2026-01-01", provider: api.OutboundAIProviderOpenAI, fixture: "openai_chat_stream.sse",
			path: "/v1/chat/completions", body: `{"model":"gpt-settle-2026-01-01","max_tokens":1000,"stream":true,"messages":[{"role":"user","content":"Capital?"}]}`,
			input: 640, output: 96, bill: providerBill{uncachedInput: 128, cachedInput: 512, output: 96},
		},
		{
			// Responses API: input_tokens includes cached_tokens;
			// output_tokens includes reasoning_tokens.
			name: "openai responses", model: "gpt-settle-2026-01-01", provider: api.OutboundAIProviderOpenAI, fixture: "openai_responses.json",
			path: "/v1/responses", body: `{"model":"gpt-settle-2026-01-01","max_output_tokens":1000,"input":"Capital of France?"}`,
			input: 900, output: 300, bill: providerBill{uncachedInput: 388, cachedInput: 512, output: 300},
		},
		{
			// Anthropic: input_tokens excludes cache reads and writes, which
			// are billed at their own rates; one-hour writes above five-minute.
			name: "anthropic message", model: "claude-settle-5", provider: api.OutboundAIProviderAnthropic, fixture: "anthropic_message.json",
			path: "/v1/messages", body: `{"model":"claude-settle-5","max_tokens":1000,"messages":[{"role":"user","content":"Capital of France?"}]}`,
			input: 4520, output: 400, bill: providerBill{uncachedInput: 20, cachedInput: 3000, cacheWrite5m: 1000, cacheWrite1h: 500, output: 400},
		},
		{
			// The final message_delta carries the whole output count.
			name: "anthropic stream", model: "claude-settle-5", provider: api.OutboundAIProviderAnthropic, fixture: "anthropic_stream.sse",
			path: "/v1/messages", body: `{"model":"claude-settle-5","max_tokens":1000,"stream":true,"messages":[{"role":"user","content":"Capital?"}]}`,
			input: 2073, output: 180, bill: providerBill{uncachedInput: 25, cachedInput: 2048, output: 180},
		},
		{
			// Gemini: promptTokenCount includes cachedContentTokenCount;
			// thinking tokens are billed as output on top of candidates.
			name: "gemini generateContent", model: "gemini-settle-2.5", provider: api.OutboundAIProviderGemini, fixture: "gemini_generate.json",
			path: "/v1beta/models/gemini-settle-2.5:generateContent", body: `{"contents":[{"role":"user","parts":[{"text":"Capital?"}]}],"generationConfig":{"maxOutputTokens":1000}}`,
			input: 800, output: 400, bill: providerBill{uncachedInput: 200, cachedInput: 600, output: 400},
		},
		{
			// Each chunk repeats the running totals; the last one counts.
			name: "gemini stream", model: "gemini-settle-2.5", provider: api.OutboundAIProviderGemini, fixture: "gemini_stream.sse",
			path: "/v1beta/models/gemini-settle-2.5:streamGenerateContent?alt=sse", body: `{"contents":[{"role":"user","parts":[{"text":"Capital?"}]}],"generationConfig":{"maxOutputTokens":1000}}`,
			input: 300, output: 180, bill: providerBill{uncachedInput: 300, output: 180},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := os.ReadFile(filepath.Join("testdata", "provider_usage", tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			contentType := "application/json"
			if strings.HasSuffix(tc.fixture, ".sse") {
				contentType = "text/event-stream"
			}
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", contentType)
				_, _ = w.Write(response)
			}))
			defer upstream.Close()
			integration, err := NewIntegration("integration-1", upstream.URL, "token", []string{"app-1"}, 100, 10, 10, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			integration.AIProvider, integration.AIPrices = tc.provider, prices
			resolver, err := NewStaticResolver([]Integration{integration})
			if err != nil {
				t.Fatal(err)
			}
			backend := NewMemoryBackend()
			handler, err := NewHandler(resolver, backend, upstream.Client())
			if err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, gatewayRequest("/i/integration-1"+tc.path, "token", "app-1", http.MethodPost, strings.NewReader(tc.body)))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
			}
			got, ok := backend.AIUsageRollup("integration-1", "app-1", tc.model)
			if !ok || got.Requests != 1 || got.UsageUnknownRequests != 0 {
				t.Fatalf("usage under %s = %+v, %t; want one call with known usage", tc.model, got, ok)
			}
			if got.InputTokens != tc.input || got.OutputTokens != tc.output {
				t.Errorf("settled %d input and %d output tokens; want %d and %d", got.InputTokens, got.OutputTokens, tc.input, tc.output)
			}
			want := tc.bill.millicents()
			if got.CostMillicents != want {
				t.Errorf("settled cost %d millicents; the provider bills %d", got.CostMillicents, want)
			}
			if daily, _ := backend.AICost("integration-1"); daily != want {
				t.Errorf("daily cost %d millicents; the provider bills %d", daily, want)
			}
		})
	}
}
