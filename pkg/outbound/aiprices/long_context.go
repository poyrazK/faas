package aiprices

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

// LongContextTier is a model's higher price for a long prompt: when a call's
// prompt (all input tokens, cached and cache writes included) exceeds
// AboveInputTokens, input-side prices are multiplied by InputPercent/100 and
// output prices by OutputPercent/100. The catalog's list prices are the
// short-prompt prices, so without the tier a long call under-counts against
// cost caps (AI gateway review round 3, finding 2).
type LongContextTier struct {
	AboveInputTokens int64
	InputPercent     int64
	OutputPercent    int64
}

// long_context.json is generated beside catalog.json from the same LiteLLM
// commit (scripts/gen_ai_price_catalog.py --long-context): per provider and
// catalog model, the three fields of its LongContextTier. It is per model and
// not per family because a family's versions differ: Claude Sonnet 4.5 costs
// more above 200k prompt tokens and Sonnet 4.6 does not.
//
//go:embed long_context.json
var longContextJSON []byte

var defaultLongContext = sync.OnceValue(func() map[string]map[string][3]int64 {
	var file struct {
		Providers map[string]map[string][3]int64 `json:"providers"`
	}
	if err := json.Unmarshal(longContextJSON, &file); err != nil {
		// Generated and covered by tests, like catalog.json.
		panic(err)
	}
	return file.Providers
})

// LongContextTierFor returns the long-context tier of a provider's catalog
// model (an Entry's Model), if it has one.
func LongContextTierFor(provider, model string) (LongContextTier, bool) {
	tier, ok := defaultLongContext()[provider][model]
	return LongContextTier{AboveInputTokens: tier[0], InputPercent: tier[1], OutputPercent: tier[2]}, ok
}

// CacheWrite1hFallback is the price of a one-hour cache write without a
// price of its own: one-hour writes cost twice the input price (five-minute
// ones 1.25 times, the cache-write price), so the higher of the two never
// under-counts them.
func CacheWrite1hFallback(cacheWrite, input int64) int64 {
	return max(cacheWrite, 2*input)
}

// HasCacheWrite1h reports whether a catalog model's provider bills cache
// writes kept for one hour: Claude, wherever it is served.
func HasCacheWrite1h(model string) bool {
	return strings.Contains(strings.ToLower(model), "claude")
}
