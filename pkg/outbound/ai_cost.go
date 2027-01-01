package outbound

import (
	"math/big"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/aiprices"
)

// AIPrice is one resolved price-list entry (ADR-990). Token prices are
// millicents per million tokens; resolution already replaced absent
// cached-input, cache-write and input-image prices with the input price and
// an absent output-image price with the output price. The other media
// prices (ADR-997) are zero when absent: Image per image, AudioMinute per
// minute of input audio and Characters per million input characters, and
// VideoSecond per second of generated video (ADR-1432).
type AIPrice struct {
	ModelPrefix string
	Input       int64
	CachedInput int64
	CacheWrite  int64
	Output      int64
	InputImage  int64
	OutputImage int64
	Image       int64
	AudioMinute int64
	Characters  int64
	VideoSecond int64
	// Built-in tool prices (ADR-1433): per web search, per file search and
	// per GB container session; zero when absent.
	WebSearch     int64
	FileSearch    int64
	CodeSessionGB int64
	// Audio token prices per million (ADR 20261019072722); resolution
	// replaces an absent one with the text price of the same kind.
	InputAudio       int64
	CachedInputAudio int64
	OutputAudio      int64
	// LongContext is the long-prompt tier: the built-in catalog's, or the
	// one an integration's own price list entry sets (ADR 20261027132936
	// amendment 3); nil when the price has none.
	LongContext *aiprices.LongContextTier
	// CacheWrite1h prices one-hour cache writes when HasCacheWrite1h is
	// set; otherwise they cost aiprices.CacheWrite1hFallback.
	CacheWrite1h    int64
	HasCacheWrite1h bool
}

// withLongContext returns price with its long-context tier applied when the
// call's prompt exceeds the tier's threshold.
func (price AIPrice) withLongContext(usage AIUsage) AIPrice {
	tier := price.LongContext
	if tier == nil || usage.InputTokens <= tier.AboveInputTokens {
		return price
	}
	scale := func(v, pct int64) int64 {
		if v > (1<<62)/max(pct, 1) {
			return v
		}
		return (v*pct + 99) / 100
	}
	for _, p := range []*int64{&price.Input, &price.CachedInput, &price.CacheWrite, &price.CacheWrite1h, &price.InputAudio,
		&price.CachedInputAudio, &price.InputImage} {
		*p = scale(*p, tier.InputPercent)
	}
	for _, p := range []*int64{&price.Output, &price.OutputAudio, &price.OutputImage} {
		*p = scale(*p, tier.OutputPercent)
	}
	return price
}

// resolveAudioPrices fills the audio token prices of a resolved price.
func resolveAudioPrices(price *AIPrice, input, cachedInput, output *int64) {
	price.InputAudio, price.CachedInputAudio, price.OutputAudio = price.Input, price.CachedInput, price.Output
	if input != nil {
		price.InputAudio = *input
	}
	if cachedInput != nil {
		price.CachedInputAudio = *cachedInput
	}
	if output != nil {
		price.OutputAudio = *output
	}
}

// resolveToolPrices fills the built-in tool prices of a resolved price.
func resolveToolPrices(price *AIPrice, webSearch, fileSearch, codeSessionGB *int64) {
	for _, field := range []struct {
		dst *int64
		src *int64
	}{{&price.WebSearch, webSearch}, {&price.FileSearch, fileSearch}, {&price.CodeSessionGB, codeSessionGB}} {
		if field.src != nil {
			*field.dst = *field.src
		}
	}
}

// resolveMediaPrices fills the media prices of a resolved price.
func resolveMediaPrices(price *AIPrice, inputImage, outputImage, image, audioMinute, characters, videoSecond *int64) {
	price.InputImage, price.OutputImage = price.Input, price.Output
	if inputImage != nil {
		price.InputImage = *inputImage
	}
	if outputImage != nil {
		price.OutputImage = *outputImage
	}
	for _, field := range []struct {
		dst *int64
		src *int64
	}{{&price.Image, image}, {&price.AudioMinute, audioMinute}, {&price.Characters, characters}, {&price.VideoSecond, videoSecond}} {
		if field.src != nil {
			*field.dst = *field.src
		}
	}
}

// ResolveAIPrices converts an API price list into settlement prices.
func ResolveAIPrices(entries []api.OutboundAIPriceEntry) []AIPrice {
	prices := make([]AIPrice, 0, len(entries))
	for _, entry := range entries {
		price := AIPrice{
			ModelPrefix: entry.ModelPrefix, Input: entry.InputMillicentsPerMTok,
			CachedInput: entry.InputMillicentsPerMTok, CacheWrite: entry.InputMillicentsPerMTok,
			Output: entry.OutputMillicentsPerMTok,
		}
		if entry.CachedInputMillicentsPerMTok != nil {
			price.CachedInput = *entry.CachedInputMillicentsPerMTok
		}
		if entry.CacheWriteMillicentsPerMTok != nil {
			price.CacheWrite = *entry.CacheWriteMillicentsPerMTok
		}
		resolveMediaPrices(&price, entry.InputImageMillicentsPerMTok, entry.OutputImageMillicentsPerMTok,
			entry.MillicentsPerImage, entry.MillicentsPerAudioMinute, entry.MillicentsPerMillionCharacters, entry.MillicentsPerVideoSecond)
		resolveToolPrices(&price, entry.MillicentsPerWebSearch, entry.MillicentsPerFileSearch, entry.MillicentsPerCodeSessionGB)
		resolveAudioPrices(&price, entry.InputAudioMillicentsPerMTok, entry.CachedInputAudioMillicentsPerMTok, entry.OutputAudioMillicentsPerMTok)
		if entry.CacheWrite1hMillicentsPerMTok != nil {
			price.CacheWrite1h, price.HasCacheWrite1h = *entry.CacheWrite1hMillicentsPerMTok, true
		}
		if tier := entry.LongContext; tier != nil {
			price.LongContext = &aiprices.LongContextTier{AboveInputTokens: tier.AboveInputTokens,
				InputPercent: tier.InputPercent, OutputPercent: tier.OutputPercent}
		}
		prices = append(prices, price)
	}
	return prices
}

// matchAIPrice picks the longest prefix that matches model; "*" matches
// any model and loses to every real prefix.
func matchAIPrice(prices []AIPrice, model string) (AIPrice, bool) {
	best, bestLen, found := AIPrice{}, -1, false
	for _, price := range prices {
		length := len(price.ModelPrefix)
		if price.ModelPrefix == "*" {
			length = 0
		} else if !strings.HasPrefix(model, price.ModelPrefix) {
			continue
		}
		if length > bestLen {
			best, bestLen, found = price, length, true
		}
	}
	return best, found
}

// aiPriceFor resolves one model's price (ADR-994): the integration's own
// list first, where "*" catches every model, then the built-in catalog for
// the integration's provider.
func aiPriceFor(integration Integration, model string) (AIPrice, bool) {
	if integration.GregaleSupplied() {
		// The customer pays the called model's price, whatever name the
		// supplier's answer carries, and never a catalog price.
		if integration.Supplied == nil {
			return AIPrice{}, false
		}
		return integration.Supplied.Price, true
	}
	if price, ok := matchAIPrice(integration.AIPrices, model); ok {
		return price, true
	}
	entry, ok := aiprices.Default().Lookup(integration.AIProvider, model)
	if !ok {
		return AIPrice{}, false
	}
	price := AIPrice{ModelPrefix: entry.Model, Input: entry.Price.Input, CachedInput: entry.Price.CachedInput,
		CacheWrite: entry.Price.CacheWrite, Output: entry.Price.Output}
	resolveMediaPrices(&price, entry.Price.InputImage, entry.Price.OutputImage, entry.Price.Image,
		entry.Price.AudioMinute, entry.Price.Characters, entry.Price.VideoSecond)
	resolveToolPrices(&price, entry.Price.WebSearch, entry.Price.FileSearch, entry.Price.CodeSessionGB)
	resolveAudioPrices(&price, entry.Price.InputAudio, entry.Price.CachedInputAudio, entry.Price.OutputAudio)
	if tier, ok := aiprices.LongContextTierFor(integration.AIProvider, entry.Model); ok {
		price.LongContext = &tier
	}
	return price, true
}

// aiCallExactCost prices one settled call of an integration exactly.
func aiCallExactCost(integration Integration, usage AIUsage) aiExactCost {
	price, ok := aiPriceFor(integration, usage.priceModel())
	if !ok {
		return aiExactCost{}
	}
	return priceExactCost(price, usage)
}

// aiCallCostMillicents prices one call of an integration, rounded up.
func aiCallCostMillicents(integration Integration, usage AIUsage) int64 {
	price, ok := aiPriceFor(integration, usage.priceModel())
	if !ok {
		return 0
	}
	return priceCostMillicents(price, usage)
}

// aiCostMillicents prices one call from a price list alone.
func aiCostMillicents(prices []AIPrice, usage AIUsage) int64 {
	price, ok := matchAIPrice(prices, usage.priceModel())
	if !ok {
		return 0
	}
	return priceCostMillicents(price, usage)
}

// aiCostFractionScale is the unit a call's cost below one millicent is kept
// in: 1/60,000,000 of a millicent, the scale priceExactCost sums at, so the
// remainder is exact.
const aiCostFractionScale = 60_000_000

// aiExactCost is a call's cost as whole millicents and the remainder below
// one millicent, in 1/aiCostFractionScale millicent.
type aiExactCost struct {
	Millicents, Fraction int64
}

// roundedUp is the cost rounded up to a whole millicent, for a reservation
// or a cap that must never under-count.
func (c aiExactCost) roundedUp() int64 {
	if c.Fraction > 0 && c.Millicents < api.MaxOutboundAICostMillicents {
		return c.Millicents + 1
	}
	return c.Millicents
}

// plus adds two costs exactly, up to the most one settlement records.
func (c aiExactCost) plus(other aiExactCost) aiExactCost {
	fraction := c.Fraction + other.Fraction
	millicents := c.Millicents + other.Millicents + fraction/aiCostFractionScale
	if millicents >= api.MaxOutboundAICostMillicents {
		return aiExactCost{Millicents: api.MaxOutboundAICostMillicents}
	}
	return aiExactCost{Millicents: millicents, Fraction: fraction % aiCostFractionScale}
}

// priceCostMillicents prices one call, rounding up to a whole millicent so
// a reservation never under-counts. Settlement keeps the exact cost instead
// (priceExactCost) and carries the remainder (ADR-20261207081550).
func priceCostMillicents(price AIPrice, usage AIUsage) int64 {
	return priceExactCost(price, usage).roundedUp()
}

// priceExactCost prices one call exactly. Uncached input excludes cached reads, cache
// writes, input image tokens and uncached audio, cached text excludes cached
// audio, and text output excludes output image and audio tokens, which have
// their own prices (ADR 20261019072722). A call is priced per image only when
// it reports no output image tokens, so a model priced both ways is not
// charged twice (ADR-997). Big integers keep amounts times prices from
// overflowing.
func priceExactCost(price AIPrice, usage AIUsage) aiExactCost {
	if !usage.Known {
		return aiExactCost{}
	}
	price = price.withLongContext(usage)
	uncachedAudio := max(usage.InputAudioTokens-usage.CachedInputAudioTokens, 0)
	uncached := max(usage.InputTokens-usage.CachedInputTokens-usage.CacheWriteTokens-usage.InputImageTokens-uncachedAudio, 0)
	cachedText := max(usage.CachedInputTokens-usage.CachedInputAudioTokens, 0)
	textOutput := max(usage.OutputTokens-usage.OutputImageTokens-usage.OutputAudioTokens, 0)
	// One-hour cache writes cost the price's own one-hour write price, or
	// the catalog's rule for them (ADR 20261027132936 amendment 3).
	writes1h := min(max(usage.CacheWrite1hTokens, 0), usage.CacheWriteTokens)
	writes5m := usage.CacheWriteTokens - writes1h
	cacheWrite1h := aiprices.CacheWrite1hFallback(price.CacheWrite, price.Input)
	if price.HasCacheWrite1h {
		cacheWrite1h = price.CacheWrite1h
	}
	// Every term is scaled to sixty million: per-million prices by 60,
	// per-image, per-second and per-use prices by 60,000,000 and per-minute
	// prices by 1,000,000.
	total := new(big.Int)
	for _, term := range [][3]int64{
		{uncached, price.Input, 60}, {cachedText, price.CachedInput, 60},
		{uncachedAudio, price.InputAudio, 60}, {usage.CachedInputAudioTokens, price.CachedInputAudio, 60},
		{usage.OutputAudioTokens, price.OutputAudio, 60},
		{writes5m, price.CacheWrite, 60}, {writes1h, cacheWrite1h, 60}, {usage.InputImageTokens, price.InputImage, 60},
		{textOutput, price.Output, 60}, {usage.OutputImageTokens, price.OutputImage, 60},
		{usage.Characters, price.Characters, 60}, {usage.AudioSeconds, price.AudioMinute, 1_000_000},
		{usage.VideoSeconds, price.VideoSecond, 60_000_000},
		{usage.WebSearches, price.WebSearch, 60_000_000}, {usage.FileSearches, price.FileSearch, 60_000_000},
		{usage.CodeSessionGB, price.CodeSessionGB, 60_000_000},
	} {
		total.Add(total, new(big.Int).Mul(big.NewInt(term[0]), big.NewInt(term[1]*term[2])))
	}
	if usage.OutputImageTokens == 0 {
		total.Add(total, new(big.Int).Mul(big.NewInt(usage.Images), big.NewInt(price.Image*60_000_000)))
	}
	quotient, remainder := new(big.Int).QuoRem(total, big.NewInt(aiCostFractionScale), new(big.Int))
	if !quotient.IsInt64() || quotient.Int64() >= api.MaxOutboundAICostMillicents {
		return aiExactCost{Millicents: api.MaxOutboundAICostMillicents}
	}
	return aiExactCost{Millicents: quotient.Int64(), Fraction: remainder.Int64()}
}
