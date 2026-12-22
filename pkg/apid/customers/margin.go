package customers

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// NegativeMargins ranks the account's customers for the UTC month of now and
// returns those whose margin is below zero in USD, most negative first
// (ADR-20261209093623 amendment 1). It is false when the customers, their
// cost, AI spend or revenue cannot be read in full: the caller must then not
// report a count, which would hide or invent a loss.
func (s *Service) NegativeMargins(ctx context.Context, acct state.Account, now time.Time) (time.Time, []api.Customer360ListEntry, bool) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	entries, ok := s.monthNegatives(ctx, acct, start, now)
	return start, entries, ok
}

// monthNegatives is NegativeMargins for the UTC month that starts at start.
func (s *Service) monthNegatives(ctx context.Context, acct state.Account, start, now time.Time) ([]api.Customer360ListEntry, bool) {
	ranking, ok := s.Ranking(ctx, acct, start, start.AddDate(0, 1, 0), now,
		RankInputs{Sort: api.Customer360SortMargin, Limit: api.Customer360MaxListed})
	if !ok || ranking.Truncated || slices.ContainsFunc(ranking.Unavailable, func(part string) bool {
		return part == PartCost || part == PartBilling || part == PartUsage || part == PartAI
	}) {
		return nil, false
	}
	return Negatives(ranking.Customers), true
}

// Negatives keeps the entries with a USD margin below zero, most negative
// first.
func Negatives(entries []api.Customer360ListEntry) []api.Customer360ListEntry {
	out := []api.Customer360ListEntry{}
	for _, e := range entries {
		if e.MarginMillicents != nil && *e.MarginMillicents < 0 && e.RevenueCurrency == api.BillingCurrency {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b api.Customer360ListEntry) int {
		return cmp.Compare(*a.MarginMillicents, *b.MarginMillicents)
	})
	return out
}
