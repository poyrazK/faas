package market_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

func TestCatalogMeasures(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	terms := shop(t, s, perCall(1), 1_000_000, 1_000_000)
	run := func(n int, outcome market.Outcome, took time.Duration) {
		t.Helper()
		for range n {
			id := uuid.NewString()
			if err := s.Reserve(ctx, id, terms, "", now, time.Hour); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Settle(ctx, id, marketstore.Result{Outcome: outcome}, now.Add(took)); err != nil {
				t.Fatal(err)
			}
		}
	}
	measured := func() marketstore.Measures {
		t.Helper()
		found, err := s.Search(ctx, marketstore.Search{}, now.Add(time.Minute))
		if err != nil || len(found) != 1 {
			t.Fatalf("found %+v (%v)", found, err)
		}
		return found[0].Measures
	}
	run(api.MarketMeasuredCallsMin-10, market.Succeeded, 200*time.Millisecond)
	run(20, market.Platform, time.Second) // says nothing about the service
	if m := measured(); m != (marketstore.Measures{}) {
		t.Fatalf("measured too few calls: %+v", m)
	}
	run(10, market.Failed, 900*time.Millisecond)
	want := marketstore.Measures{Calls: api.MarketMeasuredCallsMin, Succeeded: api.MarketMeasuredCallsMin - 10, P50: 200 * time.Millisecond, P95: 900 * time.Millisecond}
	if m := measured(); m != want {
		t.Fatalf("measured %+v, want %+v", m, want)
	}
	if calls, err := s.BuyerCalls(ctx, org, terms.SubscriptionID); err != nil || len(calls) != api.MarketCallListMax {
		t.Fatalf("%d calls (%v)", len(calls), err)
	}
	if calls, err := s.BuyerCalls(ctx, other, terms.SubscriptionID); err != nil || len(calls) != 0 {
		t.Fatalf("another organization reads %d calls (%v)", len(calls), err)
	}
	if calls, err := s.PublisherCalls(ctx, seller, "doc-summary"); err != nil || len(calls) != api.MarketCallListMax || calls[0].SubscriptionID != terms.SubscriptionID {
		t.Fatalf("%d calls for the publisher (%v)", len(calls), err)
	}
}
