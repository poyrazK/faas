package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEventRoutingImpactComparesRetainedMatches(t *testing.T) {
	forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
		ctx := context.Background()
		account, app := seedReplayPreviewApp(t, store)
		foreign, _ := seedReplayPreviewApp(t, store)
		_, _, err := store.UpsertEventSubscription(ctx, account, app, "billing.*", "invoice.paid", json.RawMessage(`{"data":{"amount":{"$gt":100}}}`))
		if err != nil {
			t.Fatal(err)
		}
		from := time.Now().UTC().Add(-time.Minute)
		publishReplayPreviewEvent(t, store, account, "small", "billing.us", 50)
		publishReplayPreviewEvent(t, store, account, "loses-route", "billing.us", 150)
		publishReplayPreviewEvent(t, store, account, "retains-route", "billing.us", 250)
		publishReplayPreviewEvent(t, store, foreign, "other-account", "billing.us", 150)
		req := api.EventRoutingImpactRequest{From: from, Until: time.Now().UTC().Add(time.Minute), EventSubscriptions: []api.EventSubscriptionSpec{
			{Source: "billing.*", Type: "invoice.paid", Filter: json.RawMessage(`{"data":{"amount":{"$gt":200}}}`)},
		}}
		got, err := store.PreviewEventRoutingImpact(ctx, account, app, req)
		if err != nil || got.Truncated || got.ExaminedCount != 3 || got.ActiveMatchCount != 2 || got.ProposedMatchCount != 1 ||
			got.LostEventCount != 1 || got.GainedEventCount != 0 || got.LossReasons["content_filter_mismatch"] != 1 || len(got.Examples) != 1 {
			t.Fatalf("impact = %+v, %v", got, err)
		}
		example := got.Examples[0]
		if example.EventID != "loses-route" || example.EventSource != "billing.us" || !example.AcceptedAt.After(from) || len(example.Changes) != 1 ||
			example.Changes[0].Source != "billing.*" || example.Changes[0].ActiveMatches != 1 || example.Changes[0].ProposedMatches != 0 {
			t.Fatalf("changed receipt = %+v", example)
		}
		wire, err := json.Marshal(got)
		if err != nil || strings.Contains(string(wire), "payload-must-stay-private") || strings.Contains(string(wire), "other-account") {
			t.Fatalf("unexpected response body %s, %v", wire, err)
		}
		if _, err := store.PreviewEventRoutingImpact(ctx, foreign, app, req); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("foreign target read = %v", err)
		}
		req.Limit = 1
		page, err := store.PreviewEventRoutingImpact(ctx, account, app, req)
		if err != nil || !page.Truncated || page.ExaminedCount != 1 || page.ActiveMatchCount != 0 || len(page.Examples) != 0 {
			t.Fatalf("earliest bounded sample = %+v, %v", page, err)
		}
		invocations, err := store.ListInvocationsForAccount(ctx, account, 100, "")
		if err != nil || len(invocations) != 0 {
			t.Fatalf("read created invocations %v, %v", invocations, err)
		}
	})
}
