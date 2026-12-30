package market

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state/market/sqlc"
)

// Search selects catalog entries. Empty fields match every service. A zero
// Limit is the largest page.
type Search struct {
	Text, Category, Kind string
	Offset, Limit        int
}

// Measures is how a service's calls went lately. It is zero until the
// service has had enough calls to say something. P50 and P95 stay zero for
// services whose calls settle after they end.
type Measures struct {
	Calls, Succeeded int64
	P50, P95         time.Duration
}

// Entry is a service in the catalog.
type Entry struct {
	Listing
	Measures Measures
}

// Search returns the published services that match, most used first.
func (s *Store) Search(ctx context.Context, q Search, now time.Time) ([]Entry, error) {
	limit := q.Limit
	if limit < 1 || limit > api.MarketCatalogPageMax {
		limit = api.MarketCatalogPageMax
	}
	rows, err := s.q.SearchListings(ctx, s.pool, sqlc.SearchListingsParams{Q: q.Text, Category: q.Category, Kind: q.Kind, MaxRows: int32(limit),
		SkipRows: int32(min(max(q.Offset, 0), math.MaxInt32))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, fmt.Errorf("search market listings: %w", err)
	}
	out, ids := make([]Entry, 0, len(rows)), make([]string, 0, len(rows))
	for _, r := range rows {
		price, err := decodePrice(r.Price)
		if err != nil {
			return nil, err
		}
		ids = append(ids, r.ID)
		out = append(out, Entry{Listing: Listing{ID: r.ID, AccountID: r.AccountID, App: r.App, Handle: r.Handle, DisplayName: r.DisplayName, Name: r.Name, Kind: r.Kind,
			Content: r.Content, Price: price}})
	}
	measures, err := s.Measures(ctx, ids, now)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Measures = measures[out[i].ID]
	}
	return out, nil
}

// Measures reads how the listings' recent calls went. A listing with too few
// calls is left out.
func (s *Store) Measures(ctx context.Context, listingIDs []string, now time.Time) (map[string]Measures, error) {
	rows, err := s.q.ListingMeasures(ctx, s.pool, sqlc.ListingMeasuresParams{ListingIds: listingIDs, Since: ts(now.Add(-api.MarketMeasureWindow))})
	if err != nil {
		return nil, fmt.Errorf("measure market listings: %w", err)
	}
	out := make(map[string]Measures, len(rows))
	for _, r := range rows {
		if r.Calls >= api.MarketMeasuredCallsMin {
			out[r.ListingID] = Measures{Calls: r.Calls, Succeeded: r.Succeeded,
				P50: time.Duration(r.P50Ms) * time.Millisecond, P95: time.Duration(r.P95Ms) * time.Millisecond}
		}
	}
	return out, nil
}

// BuyerCalls returns the newest calls of one of the organization's
// subscriptions, ended or not.
func (s *Store) BuyerCalls(ctx context.Context, orgID, subscriptionID string) ([]Call, error) {
	rows, err := s.q.BuyerCalls(ctx, s.pool, sqlc.BuyerCallsParams{SubscriptionID: subscriptionID, OrgID: orgID, MaxRows: api.MarketCallListMax})
	if err != nil {
		return nil, fmt.Errorf("list market calls: %w", err)
	}
	out := make([]Call, len(rows))
	for i, r := range rows {
		out[i] = Call{ID: r.ID, Tool: r.Tool, Outcome: r.Outcome, Running: r.State == "reserved", Refunded: r.State == "refunded", Units: r.Units,
			ChargedMillicents: r.ChargedMillicents, CreatedAt: r.CreatedAt.Time, SettledAt: timePtr(r.SettledAt)}
	}
	return out, nil
}

// PublisherCalls returns the newest calls of the account's listing. A
// buyer shows only as its subscription.
func (s *Store) PublisherCalls(ctx context.Context, accountID, name string) ([]Call, error) {
	rows, err := s.q.PublisherCalls(ctx, s.pool, sqlc.PublisherCallsParams{AccountID: accountID, Name: name, MaxRows: api.MarketCallListMax})
	if err != nil {
		return nil, fmt.Errorf("list market calls: %w", err)
	}
	out := make([]Call, len(rows))
	for i, r := range rows {
		out[i] = Call{ID: r.ID, SubscriptionID: r.SubscriptionID, Tool: r.Tool, Outcome: r.Outcome, Running: r.State == "reserved", Refunded: r.State == "refunded",
			Units: r.Units, ChargedMillicents: r.ChargedMillicents, CreatedAt: r.CreatedAt.Time, SettledAt: timePtr(r.SettledAt)}
	}
	return out, nil
}

// API is the call as the API shows it.
func (c Call) API() api.MarketCall {
	out := api.MarketCall{ID: c.ID, SubscriptionID: c.SubscriptionID, Tool: c.Tool, State: "failed", Units: c.Units, ChargedMillicents: c.ChargedMillicents,
		CreatedAt: c.CreatedAt, SettledAt: c.SettledAt, Result: c.Result}
	switch {
	case c.Running:
		out.State = "running"
	case c.Refunded:
		out.State = "refunded"
	case c.Outcome == string(market.Succeeded), c.Outcome == string(market.Disconnected):
		out.State = "succeeded"
	}
	return out
}

// ListingID finds a listing in any state by its address, with its
// publisher's account.
func (s *Store) ListingID(ctx context.Context, handle, name string) (id, accountID string, err error) {
	r, err := s.q.ListingID(ctx, s.pool, sqlc.ListingIDParams{Handle: handle, Name: name})
	if err != nil {
		return "", "", missing(err, "find market listing")
	}
	return r.ID, r.AccountID, nil
}
