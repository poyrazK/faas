package state_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCanaryEventLossHoldDeadline(t *testing.T) {
	for _, budget := range []int{0, 1} {
		t.Run(fmt.Sprintf("budget_%d", budget), func(t *testing.T) {
			forReplayPreviewStores(t, func(t *testing.T, store replayPreviewTestStore, _ *pgxpool.Pool) {
				const timeout = 2 * time.Second
				policy := &api.EventLossCanaryPolicy{Mode: api.EventLossModeCumulative, MinEvents: 4, MaxEventLoss: budget, HoldTimeout: timeout.String()}
				account, app, stable, candidate, _ := seedEventLossRelease(t, store, 3, policy)
				advancer := store.(state.CanaryAdvancer)
				recoverer := store.(state.CanaryEventLossRecoveryStore)
				observer := store.(state.CanaryEventLossStore)
				ctx := t.Context()
				if _, _, err := advancer.AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 25}); err != nil {
					t.Fatal(err)
				}
				reportCtx, report := state.WithStoredEventLossPromotion(ctx, account.ID, candidate.ID)
				final := state.CanaryAdvanceParams{ExpectedStep: 1, TrafficPercent: 100}
				if _, _, err := advancer.AdvanceCanary(reportCtx, candidate.ID, final); !errors.Is(err, state.ErrEventLossPromotionBlocked) {
					t.Fatalf("initial cutover = %+v, %v", report, err)
				}
				if report.Hold == nil || report.Hold.PredecessorDeploymentID != stable.ID || report.Hold.DeadlineAt.Sub(report.Hold.StartedAt) != timeout {
					t.Fatalf("recorded hold = %+v", report.Hold)
				}
				hold := *report.Hold
				if _, _, err := advancer.AdvanceCanary(reportCtx, candidate.ID, final); !errors.Is(err, state.ErrEventLossPromotionBlocked) ||
					report.Hold == nil || *report.Hold != hold {
					t.Fatalf("retry changed hold = %+v, %v", report.Hold, err)
				}
				if _, _, err := recoverer.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 1); !errors.Is(err, state.ErrSafeReleaseLeaseUnavailable) {
					t.Fatalf("recovery without lease = %v", err)
				}
				if err := store.(state.SafeReleaseWorkerLeaseStore).StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
					t.Fatal(err)
				}
				if d, audit, err := recoverer.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 1); err != nil || audit != 0 || d.TrafficPercent != 25 {
					t.Fatalf("recovery before expiry = %d%%, audit %d, %v", d.TrafficPercent, audit, err)
				}
				if budget == 1 {
					publishReplayPreviewEvent(t, store, account.ID, "invoice-late", "billing.us", 250)
				}
				waitForEventLossDeadline(t, hold.DeadlineAt)
				if _, audit, err := recoverer.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 0); !errors.Is(err, state.ErrCanaryStepConflict) || audit != 0 {
					t.Fatalf("stale recovery request = audit %d, %v", audit, err)
				}
				d, audit, err := recoverer.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 1)
				if err != nil {
					t.Fatal(err)
				}
				if budget == 1 {
					if audit != 0 || d.TrafficPercent != 25 {
						t.Fatalf("passing recheck changed traffic: %d%%, audit %d", d.TrafficPercent, audit)
					}
					progress, err := observer.CanaryEventLossReport(ctx, candidate.ID)
					if err != nil || progress == nil || progress.Hold != nil || progress.Gate.Status != "passed" || progress.History.ExaminedCount != 4 {
						t.Fatalf("passing recheck did not clear the hold: %+v, %v", progress, err)
					}
					if d, _, err := advancer.AdvanceCanary(ctx, candidate.ID, final); err != nil || d.TrafficPercent != 100 {
						t.Fatalf("regular cutover after recheck = %d%%, %v", d.TrafficPercent, err)
					}
					return
				}
				if audit == 0 || d.RolloutState != "aborted" || d.TrafficPercent != 0 {
					t.Fatalf("expired loss hold = %s, %d%%, audit %d", d.RolloutState, d.TrafficPercent, audit)
				}
				if s, err := store.DeploymentByID(ctx, stable.ID); err != nil || s.TrafficPercent != 100 {
					t.Fatalf("predecessor after rollback = %d%%, %v", s.TrafficPercent, err)
				}
				var decision api.RolloutDecision
				if err := json.Unmarshal(d.RolloutDecision, &decision); err != nil || decision.Rule != api.RolloutRuleAbortEventLossTimeout ||
					decision.StableDeploymentID != stable.ID || decision.EventLossPromotion == nil || decision.EventLossPromotion.Hold == nil ||
					len(decision.EventLossPromotion.History.Examples) != 1 ||
					decision.EventLossPromotion.History.Examples[0].ReceiptURL != api.EventReceiptURL("billing.us", "invoice-150") {
					t.Fatalf("rollback evidence = %s, %v", d.RolloutDecision, err)
				}
				if _, duplicateAudit, err := recoverer.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 1); !errors.Is(err, state.ErrCanaryStateInvalid) || duplicateAudit != 0 {
					t.Fatalf("repeated recovery = audit %d, %v", duplicateAudit, err)
				}
			})
		})
	}
}

func waitForEventLossDeadline(t *testing.T, deadline time.Time) {
	t.Helper()
	timer := time.NewTimer(time.Until(deadline) + 10*time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}

func TestCanaryEventLossRecoveryRejectsChangedPredecessor(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	policy := &api.EventLossCanaryPolicy{Mode: api.EventLossModeCumulative, MinEvents: 3, HoldTimeout: "100ms"}
	account, app, stable, candidate, _ := seedEventLossRelease(t, store, 3, policy)
	replacement, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, replacement.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 25}); err != nil {
		t.Fatal(err)
	}
	reportCtx, report := state.WithStoredEventLossPromotion(ctx, account.ID, candidate.ID)
	if _, _, err := store.AdvanceCanary(reportCtx, candidate.ID, state.CanaryAdvanceParams{ExpectedStep: 1, TrafficPercent: 100}); !errors.Is(err, state.ErrEventLossPromotionBlocked) ||
		report.Hold == nil || report.Hold.PredecessorDeploymentID != stable.ID {
		t.Fatalf("initial hold = %+v, %v", report, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE deployments SET traffic_percent = CASE WHEN id=$2::uuid THEN 75 ELSE 0 END, created_at = CASE WHEN id=$2::uuid THEN (SELECT created_at FROM deployments WHERE id=$1::uuid) ELSE created_at END WHERE id IN ($1::uuid,$2::uuid)", stable.ID, replacement.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	waitForEventLossDeadline(t, report.Hold.DeadlineAt)
	if _, audit, err := store.RecoverCanaryEventLoss(ctx, account.ID, app.ID, candidate.ID, 1); !errors.Is(err, state.ErrCanaryStateInvalid) || audit != 0 {
		t.Fatalf("recovery with changed predecessor = audit %d, %v", audit, err)
	}
	for id, want := range map[string]int{candidate.ID: 25, stable.ID: 0, replacement.ID: 75} {
		if d, err := store.DeploymentByID(ctx, id); err != nil || d.TrafficPercent != want {
			t.Fatalf("%s traffic = %d, want %d, err=%v", id, d.TrafficPercent, want, err)
		}
	}
}
