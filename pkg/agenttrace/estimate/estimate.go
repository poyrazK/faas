// Package estimate prices the model calls of agents that run outside Gregale
// at list price (ADR-20261228150000 amendment 1). Gregale does not know what
// the customer's contract says, so the result is an estimate and never billed.
package estimate

import (
	"math/big"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/aiprices"
)

// MicrosPerMillicent is how many units of Cost make a millicent. Prices are
// per million tokens, so a call's cost in this unit is exact.
const MicrosPerMillicent = 1_000_000

// costMax bounds one call, so a trace's sum cannot overflow.
const costMax = int64(1) << 48

// providerWords tell the catalog's provider from the names that SDKs send,
// such as azure.ai.openai, openai.chat, aws.bedrock and google.generative-ai.
// The more specific word is first.
var providerWords = []struct{ word, provider string }{
	{"bedrock", api.OutboundAIProviderBedrock}, {"vertex", api.OutboundAIProviderVertex}, {"azure", api.OutboundAIProviderAzureOpenAI},
	{"anthropic", api.OutboundAIProviderAnthropic}, {"openai", api.OutboundAIProviderOpenAI},
	{"gemini", api.OutboundAIProviderGemini}, {"google", api.OutboundAIProviderGemini},
}

// modelFamilies name the maker of a model whose provider is not known.
var modelFamilies = []struct{ prefix, provider string }{
	{"claude", api.OutboundAIProviderAnthropic}, {"gpt", api.OutboundAIProviderOpenAI}, {"o1", api.OutboundAIProviderOpenAI},
	{"o3", api.OutboundAIProviderOpenAI}, {"o4", api.OutboundAIProviderOpenAI}, {"text-embedding", api.OutboundAIProviderOpenAI},
	{"gemini", api.OutboundAIProviderGemini},
}

// Cost is a model call's list price in 1/MicrosPerMillicent millicents. ok is
// false when the model is not in the catalog or the call reported no tokens.
// The GenAI conventions count cached tokens in input; an SDK that reports more
// cached than input tokens does not, and is read so.
func Cost(provider, model string, input, output, cached int64) (micros int64, ok bool) {
	if input+output+cached <= 0 {
		return 0, false
	}
	seller, entry, ok := lookup(strings.ToLower(provider), model)
	if !ok {
		return 0, false
	}
	uncached := input - cached
	if uncached < 0 {
		uncached = input
	}
	inPercent, outPercent := int64(100), int64(100)
	if tier, tiered := aiprices.LongContextTierFor(seller, entry.Model); tiered && uncached+cached > tier.AboveInputTokens {
		inPercent, outPercent = tier.InputPercent, tier.OutputPercent
	}
	total := new(big.Int)
	for _, term := range [][3]int64{{uncached, entry.Price.Input, inPercent}, {cached, entry.Price.CachedInput, inPercent}, {output, entry.Price.Output, outPercent}} {
		total.Add(total, new(big.Int).Mul(big.NewInt(term[0]), big.NewInt(term[1]*term[2])))
	}
	total.Quo(total, big.NewInt(100))
	if !total.IsInt64() || total.Int64() > costMax {
		return costMax, true
	}
	return total.Int64(), true
}

// lookup returns the catalog's name of the provider with the model's entry.
func lookup(provider, model string) (name string, entry aiprices.Entry, ok bool) {
	for _, p := range providerWords {
		if strings.Contains(provider, p.word) {
			name = p.provider
			break
		}
	}
	if name == "" && provider != "" {
		return "", aiprices.Entry{}, false // another seller, with prices of its own
	}
	if name == "" {
		for _, f := range modelFamilies {
			if strings.HasPrefix(strings.ToLower(model), f.prefix) {
				name = f.provider
				break
			}
		}
	}
	entry, ok = aiprices.Default().Lookup(name, model)
	return name, entry, ok
}

// Millicents rounds a cost, or a sum of them, up to whole millicents.
func Millicents(micros int64) int64 {
	if micros <= 0 {
		return 0
	}
	return (micros-1)/MicrosPerMillicent + 1
}
