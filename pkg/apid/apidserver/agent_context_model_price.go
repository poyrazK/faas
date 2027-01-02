package apidserver

import (
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/aiprices"
	"github.com/onebox-faas/faas/pkg/state"
)

// agentContextModelPrice prices a model of an account's AI integration as
// the gateway does: the integration's own price list, longest prefix first,
// then the provider's catalog. A model Gregale supplies has a price of its
// own that is not in either, so it has none here.
func (s *server) agentContextModelPrice(ctx context.Context, accountID, integrationID, model string) (input, output int64, ok bool) {
	bindings, isBindings := s.store.(state.OutboundBindingStore)
	ai, isAI := s.store.(state.OutboundAIStore)
	if !isBindings || !isAI {
		return 0, 0, false
	}
	offers, err := bindings.ListOutboundIntegrationOffers(ctx, accountID)
	if err != nil {
		return 0, 0, false
	}
	i := slices.IndexFunc(offers, func(o state.OutboundIntegrationOffer) bool { return strings.EqualFold(o.ID, integrationID) })
	if i < 0 || offers[i].CredentialSource == "gregale" {
		return 0, 0, false
	}
	list, err := ai.GetOutboundAIPrices(ctx, accountID, integrationID)
	if err != nil {
		return 0, 0, false
	}
	if entry, found := longestPrefixPrice(list.Entries, model); found {
		return entry.InputMillicentsPerMTok, entry.OutputMillicentsPerMTok, true
	}
	entry, found := aiprices.Default().Lookup(offers[i].AIProvider, model)
	return entry.Price.Input, entry.Price.Output, found
}

// longestPrefixPrice picks the entry whose prefix matches most of model;
// "*" matches any model and loses to every other one.
func longestPrefixPrice(entries []api.OutboundAIPriceEntry, model string) (api.OutboundAIPriceEntry, bool) {
	best, length := api.OutboundAIPriceEntry{}, -1
	for _, e := range entries {
		n := len(e.ModelPrefix)
		if e.ModelPrefix == "*" {
			n = 0
		} else if !strings.HasPrefix(model, e.ModelPrefix) {
			continue
		}
		if n > length {
			best, length = e, n
		}
	}
	return best, length >= 0
}
