package state_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEventSubscriptionsFollowProductionCutover(t *testing.T) {
	forRecipientClaimStores(t, func(t *testing.T, store recipientClaimTestStore, _ *pgxpool.Pool) {
		ctx := t.Context()
		account, err := store.CreateAccount(ctx, "event-release@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, Slug: "event-release",
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 512, MaxConcurrency: 5})
		if err != nil {
			t.Fatal(err)
		}
		create := func(filter string, traffic int) state.Deployment {
			t.Helper()
			config := &state.DeploymentEventSubscriptionConfig{MaxApp: 20, MaxAccount: 50,
				Subscriptions: []api.EventSubscriptionSpec{{Source: "orders", Type: "order.paid", Filter: json.RawMessage(filter)}}}
			d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config),
				state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
					TrafficPercent: traffic, TrafficPercentExplicit: true})
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		publish := func(filter string) string {
			t.Helper()
			id := uuid.NewString()
			event, err := (events.Envelope{ID: id, Source: "orders", Type: "order.paid",
				Data: json.RawMessage(filter)}).Normalize(account.ID, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.AppendEvent(ctx, "apid", "event.published", &account.ID, payload); err != nil {
				t.Fatal(err)
			}
			receipt, err := store.EventReceipt(ctx, account.ID, event.Source, event.ID, state.EventReceiptCursor{}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if receipt.RecipientCount != 1 {
				t.Fatalf("event %s captured %d recipients, want one", id, receipt.RecipientCount)
			}
			return receipt.Recipients[0].SubscriptionID
		}
		old := create(`{"data":{"region":"old"}}`, 100)
		if err := store.UpdateDeploymentStatus(ctx, old.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
		oldFilter := `{"region":"old"}`
		newFilter := `{"region":"new"}`
		oldSubscription := publish(oldFilter)
		candidate := create(`{"data":{"region":"new"}}`, 0)
		if err := store.UpdateDeploymentStatus(ctx, candidate.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
		if got := publish(oldFilter); got != oldSubscription {
			t.Fatalf("dark candidate changed subscription to %s", got)
		}
		if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100); err != nil {
			t.Fatal(err)
		}
		newSubscription := publish(newFilter)
		if newSubscription == oldSubscription {
			t.Fatal("cutover retained the old filter")
		}
		if _, err := store.UpdateDeploymentTraffic(ctx, old.ID, 100); err != nil {
			t.Fatal(err)
		}
		if got := publish(oldFilter); got != oldSubscription {
			t.Fatalf("rollback selected %s, want stable original subscription %s", got, oldSubscription)
		}
	})
}
