package state_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCumulativeCanaryEventLossPersistsAcrossBatchesAndRetention(t *testing.T) {
	for _, budget := range []int{0, 1} {
		t.Run(fmt.Sprintf("budget_%d", budget), func(t *testing.T) {
			forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
				policy := &api.EventLossCanaryPolicy{Mode: api.EventLossModeCumulative, MinEvents: 3, MaxEventLoss: budget, Limit: 2}
				account, _, stable, candidate, _ := seedEventLossRelease(t, store, 3, policy)
				observer := store.(state.CanaryEventLossStore)
				advancer := store.(state.CanaryAdvancer)
				ctx := t.Context()
				partial, _, err := advancer.AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 25})
				if err != nil || partial.TrafficPercent != 25 {
					t.Fatalf("intermediate step = %d%%, %v", partial.TrafficPercent, err)
				}
				final := state.CanaryAdvanceParams{ExpectedStep: 1, TrafficPercent: 100}
				reportCtx, report := state.WithStoredEventLossPromotion(ctx, account.ID, candidate.ID)
				_, _, err = advancer.AdvanceCanary(reportCtx, candidate.ID, final)
				if !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.History.ExaminedCount != 2 || !report.History.Truncated {
					t.Fatalf("first bounded cutover check = %+v, %v", report, err)
				}
				if err := observer.SampleCanaryEventLoss(ctx, candidate.ID); err != nil {
					t.Fatal(err)
				}
				if err := observer.SampleCanaryEventLoss(ctx, candidate.ID); err != nil {
					t.Fatal(err)
				}
				progress, err := observer.CanaryEventLossReport(ctx, candidate.ID)
				if err != nil || progress == nil || progress.MinEvents != 3 || progress.History.ExaminedCount != 3 ||
					progress.History.Truncated || progress.Gate.LostEventCount != 1 || len(progress.History.Examples) != 1 ||
					progress.History.Examples[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") {
					t.Fatalf("persisted observation = %+v, %v", progress, err)
				}
				pruneCanaryEventLossReceipts(t, store, 3)
				result, _, err := advancer.AdvanceCanary(reportCtx, candidate.ID, final)
				if budget == 0 {
					if !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.Code != api.CodeEventLossBudgetExceeded ||
						report.History.ExaminedCount != 3 || report.Gate.LostEventCount != 1 {
						t.Fatalf("budget zero after expiry = %+v, %v", report, err)
					}
					for id, want := range map[string]int{candidate.ID: 25, stable.ID: 75} {
						d, err := store.DeploymentByID(ctx, id)
						if err != nil || d.TrafficPercent != want {
							t.Fatalf("%s traffic %d, want %d, err=%v", id, d.TrafficPercent, want, err)
						}
					}
				} else {
					if err != nil || result.TrafficPercent != 100 || report.Gate.Status != "passed" || report.History.ExaminedCount != 3 {
						t.Fatalf("budget one after expiry = %+v, %d%%, %v", report, result.TrafficPercent, err)
					}
					if got, err := observer.CanaryEventLossReport(ctx, candidate.ID); err != nil || got != nil {
						t.Fatalf("observation after cutover = %+v, %v", got, err)
					}
				}
			})
		})
	}
}

func pruneCanaryEventLossReceipts(t *testing.T, store replayPreviewTestStore, count int) {
	t.Helper()
	worker := store.(state.PublishedEventWorkStore)
	retention := store.(state.PublishedEventRetentionStore)
	ctx := t.Context()
	for range count {
		receipt, err := worker.ClaimDuePublishedEvent(ctx, time.Now().Add(time.Second))
		if err != nil || receipt == nil {
			t.Fatalf("claim before pruning = %+v, %v", receipt, err)
		}
		if err := worker.FinishPublishedEvent(ctx, receipt.ID, receipt.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := retention.PruneSettledPublishedEvents(ctx, time.Now().AddDate(1, 0, 0), 100); err != nil || int(n) != count {
		t.Fatalf("pruned %d, want %d, err=%v", n, count, err)
	}
}

func TestCumulativeCanaryEventLossHoldsOnMissingEvidence(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired_%t", expired), func(t *testing.T) {
			forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
				policy := &api.EventLossCanaryPolicy{Mode: api.EventLossModeCumulative, MinEvents: 4, MaxEventLoss: 3}
				account, app, _, candidate, _ := seedEventLossRelease(t, store, 2, policy)
				observer := store.(state.CanaryEventLossStore)
				ctx, report := state.WithStoredEventLossPromotion(t.Context(), account.ID, candidate.ID)
				cutover := func(code string) {
					t.Helper()
					_, _, err := store.(state.CanaryAdvancer).AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 100})
					if !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.Code != code {
						t.Fatalf("gate = %+v, %v, want %s", report.Gate, err, code)
					}
				}
				if expired {
					pruneCanaryEventLossReceipts(t, store, 3) // receipts still pending at expiry
				} else {
					cutover(api.CodeEventLossMinimumSamples)
					subscriptions, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
					if err != nil || len(subscriptions) != 1 {
						t.Fatalf("subscriptions = %v, %v", subscriptions, err)
					}
					sub := subscriptions[0]
					if err := store.DeleteEventSubscription(ctx, sub.ID, account.ID, app.ID); err != nil {
						t.Fatal(err)
					}
					if _, _, err := store.UpsertEventSubscription(ctx, account.ID, app.ID, sub.Source, sub.Type, sub.Filter); err != nil {
						t.Fatal(err)
					}
				}
				cutover(api.CodeEventLossObservationStale)
				observed, err := observer.CanaryEventLossReport(ctx, candidate.ID)
				if err != nil || observed == nil || observed.Gate.Code != api.CodeEventLossObservationStale {
					t.Fatalf("stale observation = %+v, %v", observed, err)
				}
			})
		})
	}
}

func TestCumulativeCanaryEventLossPostgresWaitsForAcceptance(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	policy := &api.EventLossCanaryPolicy{Mode: api.EventLossModeCumulative, MinEvents: 3, MaxEventLoss: 1}
	account, _, _, candidate, _ := seedEventLossRelease(t, store, 2, policy)
	if err := store.SampleCanaryEventLoss(ctx, candidate.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	lateReceipt := `{"id":"invoice-in-flight","source":"billing.us","type":"invoice.paid","time":"1990-01-01T00:00:00Z","data":{"amount":175}}`
	if _, err := tx.Exec(ctx, "INSERT INTO events (actor,kind,subject,data) VALUES ('apid','event.published',$1,$2::jsonb)", account.ID, lateReceipt); err != nil {
		t.Fatal(err)
	}
	checkCtx, report := state.WithStoredEventLossPromotion(ctx, account.ID, candidate.ID)
	done := make(chan error, 1)
	go func() {
		_, _, err := store.AdvanceCanary(checkCtx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 100})
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))", tx.Conn().PgConn().PID()).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("cutover finished before accepted event committed: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("cutover did not wait for the publisher")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.LostEventCount != 2 || report.History.ExaminedCount != 4 {
		t.Fatalf("cutover with concurrent acceptance = %+v, %v", report, err)
	}
}
