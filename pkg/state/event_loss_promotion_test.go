package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func seedEventLossPromotion(t *testing.T, store replayPreviewTestStore) (state.Account, state.App, state.Deployment, state.Deployment, api.EventLossPromotionPolicy) {
	t.Helper()
	return seedEventLossRelease(t, store, 0, nil)
}

func seedEventLossApp(t *testing.T, store replayPreviewTestStore) (state.Account, state.App) {
	t.Helper()
	ctx := t.Context()
	account, err := store.CreateAccount(ctx, "event-loss-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), Slug: "invoice-worker", AccountID: account.ID, Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 512, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	return account, app
}

func seedEventLossRelease(t *testing.T, store replayPreviewTestStore, steps int, stored *api.EventLossCanaryPolicy) (state.Account, state.App, state.Deployment, state.Deployment, api.EventLossPromotionPolicy) {
	t.Helper()
	ctx := t.Context()
	account, app := seedEventLossApp(t, store)
	create := func(filter string, traffic, steps int, policy *api.EventLossCanaryPolicy) state.Deployment {
		t.Helper()
		config := &state.DeploymentEventSubscriptionConfig{MaxApp: 20, MaxAccount: 50, Subscriptions: []api.EventSubscriptionSpec{{
			Source: "billing.*", Type: "invoice.paid", Filter: json.RawMessage(filter),
		}}, EventLossPolicy: policy}
		proposal := state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, TrafficPercent: traffic, TrafficPercentExplicit: true,
		}
		if steps > 0 {
			proposal.CanaryPreset, proposal.CanaryTotalSteps, proposal.RolloutState = "balanced", steps, "pending"
		}
		d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), proposal)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	serving := create(`{"data":{"amount":{"$gt":100}}}`, 100, 0, nil)
	candidate := create(`{"data":{"amount":{"$gt":200}}}`, 0, steps, stored)
	policy := api.EventLossPromotionPolicy{From: time.Now().Add(-time.Minute), Until: time.Now().Add(time.Minute)}
	publishReplayPreviewEvent(t, store, account.ID, "invoice-50", "billing.us", 50)
	publishReplayPreviewEvent(t, store, account.ID, "invoice-150", "billing.us", 150)
	publishReplayPreviewEvent(t, store, account.ID, "invoice-250", "billing.us", 250)
	return account, app, serving, candidate, policy
}

func TestEventLossCanaryChecksOnlyFinalStep(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget int
		limit  int
		code   string
	}{
		{name: "blocks lost invoice", budget: 0, limit: 3, code: api.CodeEventLossBudgetExceeded},
		{name: "holds truncated scan", budget: 1, limit: 2, code: api.CodeEventLossScanTruncated},
		{name: "allows one loss", budget: 1, limit: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
				stored := &api.EventLossCanaryPolicy{Lookback: "15m", MaxEventLoss: tc.budget, Limit: tc.limit}
				account, app, serving, candidate, _ := seedEventLossRelease(t, store, 3, stored)
				advancer := store.(state.CanaryAdvancer)
				holds := store.(state.RolloutDecisionStore)
				ctx, report := state.WithStoredEventLossPromotion(t.Context(), account.ID, candidate.ID)
				step, _, err := advancer.AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 25})
				if err != nil || step.TrafficPercent != 25 || report.Gate.Status != "" {
					t.Fatalf("intermediate step: %d%%, report=%+v err=%v", step.TrafficPercent, report, err)
				}
				final := state.CanaryAdvanceParams{ExpectedStep: 1, TrafficPercent: 100, RequireSafeReleaseLease: true,
					Decision: encodedDecision(t, api.RolloutRuleAdvanceHealthy, 1)}
				if err := store.(state.SafeReleaseWorkerLeaseStore).StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
					t.Fatal(err)
				}
				result, _, err := advancer.AdvanceCanary(ctx, candidate.ID, final)
				raw, holdErr := holds.LatestRolloutHold(ctx, candidate.ID)
				if holdErr != nil {
					t.Fatal(holdErr)
				}
				wantFilter := "200"
				if tc.code == "" {
					if err != nil || result.TrafficPercent != 100 || report.Gate.Status != "passed" || report.Gate.LostEventCount != 1 || len(raw) != 0 {
						t.Fatalf("final step: %d%% report=%+v hold=%s err=%v", result.TrafficPercent, report, raw, err)
					}
					var decision api.RolloutDecision
					if err := json.Unmarshal(result.RolloutDecision, &decision); err != nil || decision.EventLossPromotion == nil || decision.EventLossPromotion.Gate != report.Gate {
						t.Fatalf("final rollout decision %s, err=%v", result.RolloutDecision, err)
					}
				} else {
					wantFilter = "100"
					if !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.Code != tc.code {
						t.Fatalf("blocked result = %+v, %v", report, err)
					}
					var decision api.RolloutDecision
					if err := json.Unmarshal(raw, &decision); err != nil || decision.Rule != api.RolloutRuleHoldEventLoss ||
						decision.TrafficPercent != 25 || decision.EventLossPromotion == nil || decision.EventLossPromotion.Gate != report.Gate {
						t.Fatalf("hold decision %s, err=%v", raw, err)
					}
					for id, want := range map[string]int{candidate.ID: 25, serving.ID: 75} {
						d, err := store.DeploymentByID(ctx, id)
						if err != nil || d.TrafficPercent != want {
							t.Fatalf("%s traffic=%d want=%d err=%v", id, d.TrafficPercent, want, err)
						}
					}
					final.RequireSafeReleaseLease = false
					if _, _, err := advancer.AdvanceCanary(t.Context(), candidate.ID, final); !errors.Is(err, state.ErrEventLossPromotionBlocked) {
						t.Fatalf("manual advance bypassed saved policy: %v", err)
					}
				}
				subs, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
				if err != nil || len(subs) == 0 {
					t.Fatalf("subscriptions = %+v, %v", subs, err)
				}
				for _, sub := range subs {
					if sub.Enabled != strings.Contains(string(sub.Filter), wantFilter) {
						t.Fatalf("enabled subscriptions did not follow checked cutover: %+v", sub)
					}
				}
			})
		})
	}
}

func TestStoredEventLossPolicyCannotBeOverriddenAtPromotion(t *testing.T) {
	forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
		stored := &api.EventLossCanaryPolicy{Lookback: "15m"}
		account, _, serving, candidate, explicit := seedEventLossRelease(t, store, 0, stored)
		ctx, report := state.WithStoredEventLossPromotion(t.Context(), account.ID, candidate.ID)
		if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, serving.ID); !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.Code != api.CodeEventLossBudgetExceeded {
			t.Fatalf("promotion ignored saved budget: %+v, %v", report, err)
		}
		explicit.MaxEventLoss = 1
		ctx, report = state.WithEventLossPromotion(t.Context(), account.ID, candidate.ID, explicit)
		if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, serving.ID); !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.MaxEventLoss != 0 {
			t.Fatalf("explicit policy bypassed saved budget: %+v, %v", report, err)
		}
	})
}

func TestEventLossCanaryFirstActivationChecksHistory(t *testing.T) {
	forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
		account, app := seedEventLossApp(t, store)
		config := &state.DeploymentEventSubscriptionConfig{
			MaxApp: 20, MaxAccount: 50, Subscriptions: []api.EventSubscriptionSpec{},
			EventLossPolicy: &api.EventLossCanaryPolicy{Lookback: "15m"},
		}
		ctx := t.Context()
		candidate, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, TrafficPercent: 1, CanaryPreset: "balanced", CanaryTotalSteps: 4, RolloutState: "pending",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, candidate.ID); !errors.Is(err, state.ErrEventLossPromotionBlocked) {
			t.Fatalf("first activation without retained history: %v", err)
		}
		d, err := store.DeploymentByID(ctx, candidate.ID)
		if err != nil || d.Status == state.DeployLive {
			t.Fatalf("first release became live without passing the gate: %s, %v", d.Status, err)
		}
		publishReplayPreviewEvent(t, store, account.ID, "invoice-250", "billing.us", 250)
		if err := store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
			t.Fatal(err)
		}
		if d, err := store.DeploymentByID(ctx, candidate.ID); err != nil || d.Status != state.DeployLive || d.TrafficPercent != 100 {
			t.Fatalf("first release after passing the gate: %s, %d%%, %v", d.Status, d.TrafficPercent, err)
		}
	})
}

func TestEventLossPromotionUsesStoredRelease(t *testing.T) {
	forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
		account, app, serving, candidate, policy := seedEventLossPromotion(t, store)
		ctx, failed := state.WithEventLossPromotion(t.Context(), account.ID, candidate.ID, policy)
		_, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, serving.ID)
		if !errors.Is(err, state.ErrEventLossPromotionBlocked) || failed.Gate.Status != "failed" || failed.Gate.LostEventCount != 1 ||
			failed.History.ActiveMatchCount != 2 || failed.History.ProposedMatchCount != 1 || len(failed.History.Examples) != 1 || failed.History.Examples[0].EventID != "invoice-150" {
			t.Fatalf("zero-budget result = %+v, %v", failed, err)
		}
		policy.MaxEventLoss, policy.Limit = 1, 2
		ctx, truncated := state.WithEventLossPromotion(t.Context(), account.ID, candidate.ID, policy)
		if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, serving.ID); !errors.Is(err, state.ErrEventLossPromotionBlocked) || truncated.Gate.Status != "inconclusive" {
			t.Fatalf("truncated result = %+v, %v", truncated, err)
		}
		for id, want := range map[string]int{candidate.ID: 0, serving.ID: 100} {
			d, err := store.DeploymentByID(t.Context(), id)
			if err != nil || d.TrafficPercent != want {
				t.Fatalf("%s traffic=%d want=%d err=%v", id, d.TrafficPercent, want, err)
			}
		}
		policy.Limit = 3
		ctx, passed := state.WithEventLossPromotion(t.Context(), account.ID, candidate.ID, policy)
		updated, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, serving.ID)
		if err != nil || updated.TrafficPercent != 100 || passed.Gate.Status != "passed" || passed.ActiveSHA256 != failed.ActiveSHA256 ||
			passed.ProposedSHA256 != failed.ProposedSHA256 || passed.ActiveSHA256 == passed.ProposedSHA256 || len(passed.ActiveSHA256) != 64 {
			t.Fatalf("promotion result = %+v traffic=%d err=%v", passed, updated.TrafficPercent, err)
		}
		subs, err := store.ListEventSubscriptionsForApp(t.Context(), app.ID)
		if err != nil || len(subs) != 2 {
			t.Fatalf("subscriptions after cutover = %+v, %v", subs, err)
		}
		for _, sub := range subs {
			if sub.Enabled != strings.Contains(string(sub.Filter), "200") {
				t.Fatalf("subscription set did not follow checked cutover: %+v", sub)
			}
		}
	})
}

func TestEventLossPromotionPostgresSeesConcurrentMatcherEdit(t *testing.T) {
	store, pool, _ := pgStoreWithPool(t)
	account, app, serving, candidate, policy := seedEventLossPromotion(t, store)
	subs, err := store.ListEventSubscriptionsForApp(t.Context(), app.ID)
	if err != nil || len(subs) != 1 {
		t.Fatalf("subscriptions = %+v, %v", subs, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `UPDATE event_subscriptions SET schema_versions = ARRAY['v2'] WHERE id = $1`, subs[0].ID); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE event_subscriptions SET schema_versions = '{}' WHERE id = $1`, subs[0].ID); err != nil {
		t.Fatal(err)
	}
	guardedCtx, report := state.WithEventLossPromotion(ctx, account.ID, candidate.ID, policy)
	done := make(chan error, 1)
	go func() {
		_, err := store.UpdateDeploymentTraffic(guardedCtx, candidate.ID, 100, serving.ID)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE query LIKE '-- name: LockEventLossPromotionSubscriptions%'
			AND $1::int = ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("promotion did not wait for the edit: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("promotion did not reach the subscription lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, state.ErrEventLossPromotionBlocked) || report.Gate.LostEventCount != 1 {
		t.Fatalf("promotion used stale input: %+v %v", report, err)
	}
}
