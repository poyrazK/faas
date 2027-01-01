package aiprices

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261027132936 — long-context tiers are per model (amendment 5), as
// the providers' price pages list them.
func TestLongContextTierFor(t *testing.T) {
	openAI := LongContextTier{AboveInputTokens: 272_000, InputPercent: 200, OutputPercent: 150}
	above200k := LongContextTier{AboveInputTokens: 200_000, InputPercent: 200, OutputPercent: 150}
	haiku := LongContextTier{AboveInputTokens: 100_000, InputPercent: 500, OutputPercent: 500}
	for _, tc := range []struct {
		provider, model string
		want            LongContextTier // zero: one price at every length
	}{
		{api.OutboundAIProviderOpenAI, "gpt-5.4", openAI},
		{api.OutboundAIProviderOpenAI, "gpt-6.3-astra", openAI},
		{api.OutboundAIProviderOpenAI, "gpt-6.3-astra-2099-01-01", openAI},
		{api.OutboundAIProviderOpenAI, "gpt-5.4-mini", LongContextTier{}},
		{api.OutboundAIProviderOpenAI, "gpt-4.1", LongContextTier{}},
		{api.OutboundAIProviderAzureOpenAI, "gpt-5.6-sol", openAI},
		{api.OutboundAIProviderGemini, "gemini-2.5-pro", above200k},
		{api.OutboundAIProviderGemini, "models/gemini-3.1-pro-preview", above200k},
		{api.OutboundAIProviderGemini, "gemini-4-carbon", LongContextTier{}},
		{api.OutboundAIProviderAnthropic, "claude-haiku-5-5", haiku},
		{api.OutboundAIProviderBedrock, "in.anthropic.claude-haiku-5-5", haiku},
		{api.OutboundAIProviderBedrock, "anthropic.claude-sonnet-4-5-20250929-v1:0", above200k},
		// Claude 4.6 and later cost the same at every length.
		{api.OutboundAIProviderAnthropic, "claude-sonnet-4-6", LongContextTier{}},
		{api.OutboundAIProviderVertex, "claude-sonnet-4-6@default", LongContextTier{}},
		{api.OutboundAIProviderAnthropic, "claude-opus-5-6", LongContextTier{}},
	} {
		entry, ok := Default().Lookup(tc.provider, tc.model)
		if !ok {
			t.Errorf("%s/%s has no price", tc.provider, tc.model)
			continue
		}
		got, ok := LongContextTierFor(tc.provider, entry.Model)
		if got != tc.want || ok != (tc.want != LongContextTier{}) {
			t.Errorf("%s/%s tier = %+v, %v; want %+v", tc.provider, tc.model, got, ok, tc.want)
		}
	}
}

// Every generated tier names a catalog model and is one a customer price
// list could hold too.
func TestLongContextTiersAreValid(t *testing.T) {
	for provider, models := range defaultLongContext() {
		for model, row := range models {
			tier := &api.OutboundAILongContextTier{AboveInputTokens: row[0], InputPercent: row[1], OutputPercent: row[2]}
			if !tier.Valid() {
				t.Errorf("%s/%s tier = %v", provider, model, row)
			}
			if _, ok := Default().providers[provider][model]; !ok {
				t.Errorf("%s/%s has a tier and no price", provider, model)
			}
		}
	}
}

// Prices read on the providers' own pages on 2027-01-01. An older sibling's
// price must not stand in for these (claude-opus-5 costs more than 5.6).
func TestProviderListPrices(t *testing.T) {
	for _, tc := range []struct {
		provider, model                   string
		input, cached, cacheWrite, output int64
	}{
		{api.OutboundAIProviderAnthropic, "claude-opus-5-6", 400_000, 20_000, 500_000, 2_000_000},
		{api.OutboundAIProviderAnthropic, "claude-sonnet-5-6", 200_000, 10_000, 250_000, 1_000_000},
		{api.OutboundAIProviderOpenAI, "gpt-5.6-sol", 500_000, 50_000, 625_000, 3_000_000},
		{api.OutboundAIProviderOpenAI, "gpt-6.3-astra", 800_000, 40_000, 1_000_000, 4_000_000},
	} {
		entry, ok := Default().Lookup(tc.provider, tc.model)
		p := entry.Price
		if !ok || entry.Model != tc.model || p.Input != tc.input || p.CachedInput != tc.cached || p.CacheWrite != tc.cacheWrite || p.Output != tc.output {
			t.Errorf("%s = %+v, %v", tc.model, entry, ok)
		}
	}
}
