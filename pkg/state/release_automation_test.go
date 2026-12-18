package state_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseAutomationPostgresFencesAndDurableProofWork(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	_, app, base, _ := bindingPromotionFixture(t, store)
	policy, err := store.SetReleaseAutomation(ctx, app.ID, true, 0, "")
	if err != nil || policy.Mode != api.ReleaseAutomationEnabled {
		t.Fatalf("enable = %+v (%v)", policy, err)
	}
	create := func(commit string) state.Deployment {
		t.Helper()
		stage, err := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID})
		if err != nil {
			t.Fatal(err)
		}
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub, CommitSHA: commit,
			TrafficPercentExplicit: true, ImageDigest: "sha256:" + strings.Repeat("1", 64), StageState: stage})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/test/"+d.ID, "test/"+d.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateDeploymentStatus(ctx, d.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
		d, err = store.DeploymentByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	candidate := create(strings.Repeat("a", 40))
	claims, err := store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), 1)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claim = %+v (%v)", claims, err)
	}
	review := func() api.AppReleaseReview {
		t.Helper()
		view, err := store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	const attempt = "0123456789abcdef0123456789abcdef"
	request := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID}
	write := func(d state.Deployment, review api.AppReleaseReview) error {
		guard := state.WithReleaseAutomationFence(ctx, claims[0], d, review)
		guard = state.ContextWithDeploymentPromotion(guard, attempt, request)
		_, err := store.UpdateDeploymentTraffic(guard, d.ID, 100, base.ID)
		return err
	}
	oldReview := review()
	latest := create(strings.Repeat("b", 40))
	if err := write(candidate, oldReview); !errors.Is(err, state.ErrReleaseReviewChanged) {
		t.Fatalf("stale candidate write: %v", err)
	}
	if err := write(latest, review()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareDeploymentRollback(ctx, app.ID, base.ID); err != nil {
		t.Fatal(err)
	}
	pause, err := store.ReadReleaseAutomation(ctx, app.ID)
	if err != nil || pause.Mode != api.ReleaseAutomationPaused || pause.Generation <= policy.Generation {
		t.Fatalf("rollback did not pause automation: %+v (%v)", pause, err)
	}
	if _, err := store.SetReleaseAutomation(ctx, app.ID, true, pause.Generation, ""); !errors.Is(err, state.ErrReleaseAutomationRollback) {
		t.Fatalf("resumed before rollback settled: %v", err)
	}
	now := time.Now()
	due, err := store.ClaimAutomaticPromotionProofs(ctx, now.Add(-time.Minute), now.Add(time.Minute), 1)
	if err != nil || len(due) != 1 || due[0].AttemptID != attempt {
		t.Fatalf("durable verification work = %+v (%v)", due, err)
	}
	if due, err := store.ClaimAutomaticPromotionProofs(ctx, now.Add(-time.Minute), now.Add(time.Minute), 1); err != nil || len(due) != 0 {
		t.Fatalf("one receipt had multiple workers: %+v (%v)", due, err)
	}
}

func TestReleaseAutomationPostgresBalancedCanary(t *testing.T) {
	for _, abort := range []bool{false, true} {
		name := "complete"
		if abort {
			name = "abort"
		}
		t.Run(name, func(t *testing.T) {
			store, _, ctx := pgStoreWithPool(t)
			acct, app, base, _ := bindingPromotionFixture(t, store)
			policy, err := store.SetReleaseAutomation(ctx, app.ID, true, 0, api.ReleaseAutomationBalanced)
			if err != nil || policy.Rollout != api.ReleaseAutomationBalanced {
				t.Fatalf("enable balanced: %+v (%v)", policy, err)
			}
			stage, err := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID})
			if err != nil {
				t.Fatal(err)
			}
			candidate, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
				CommitSHA: strings.Repeat("a", 40), TrafficPercentExplicit: true, StageState: stage,
				ImageDigest: "sha256:" + strings.Repeat("1", 64)})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/test/"+candidate.ID, "test/"+candidate.ID, 4096); err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateDeploymentStatus(ctx, candidate.ID, state.DeployLive, ""); err != nil {
				t.Fatal(err)
			}
			candidate, err = store.DeploymentByID(ctx, candidate.ID)
			if err != nil {
				t.Fatal(err)
			}
			claims, err := store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), 1)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claim: %+v (%v)", claims, err)
			}
			review, err := store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
			if err != nil {
				t.Fatal(err)
			}
			guard := state.WithReleaseAutomationFence(ctx, claims[0], candidate, review)
			if _, err := store.UpdateDeploymentTraffic(guard, candidate.ID, 1, base.ID); !errors.Is(err, state.ErrSafeReleaseLeaseUnavailable) {
				t.Fatalf("start without lease: %v", err)
			}
			if err := store.StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
				t.Fatal(err)
			}
			started, err := store.UpdateDeploymentTraffic(guard, candidate.ID, 1, base.ID)
			if err != nil || started.TrafficPercent != 1 || started.CanaryTotalSteps != 4 ||
				started.RolloutState != "rolling_out" || !started.IsAutomaticStagedCanary() {
				t.Fatalf("start: %+v (%v)", started, err)
			}
			if _, err := store.LatestDefaultDeploymentPromotion(ctx, app.ID, candidate.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("canary start advertised a production cutover: %v", err)
			}
			if abort {
				d, _, err := store.RecoverRolloutForDeployment(ctx, app.ID, candidate.ID, base.ID, "abort", "test health regression")
				if err != nil || d.RolloutState != "aborted" || d.TrafficPercent != 0 {
					t.Fatalf("abort: %+v (%v)", d, err)
				}
				want, err := store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope)
				if err != nil || want.ID != base.ID || want.TrafficPercent != 100 {
					t.Fatalf("restore predecessor: %+v (%v)", want, err)
				}
				policy, err := store.ReadReleaseAutomation(ctx, app.ID)
				if err != nil || policy.Mode != api.ReleaseAutomationPaused || policy.Blocker != "canary_aborted" {
					t.Fatalf("paused policy: %+v (%v)", policy, err)
				}
				if _, err := store.LatestDefaultDeploymentPromotion(ctx, app.ID, candidate.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("aborted canary advertised a production cutover: %v", err)
				}
				return
			}
			accountID := uuid.MustParse(acct.ID)
			for step, percent := range []int{10, 50, 100} {
				d, _, err := store.AdvanceCanary(ctx, candidate.ID, state.CanaryAdvanceParams{
					ExpectedStep: step, TrafficPercent: percent, Audit: state.DeploymentAudit{AccountID: &accountID, Actor: "test"},
				})
				if err != nil || d.TrafficPercent != percent {
					t.Fatalf("step %d: %+v (%v)", step, d, err)
				}
			}
			receipt, err := store.LatestDefaultDeploymentPromotion(ctx, app.ID, candidate.ID)
			if err != nil || !receipt.Automatic || receipt.DeploymentID != candidate.ID ||
				strings.ReplaceAll(receipt.ExpectedServingDeploymentID, "-", "") != strings.ReplaceAll(base.ID, "-", "") ||
				receipt.AcceptedAt.Before(*started.RolloutStartedAt) {
				t.Fatalf("completed canary receipt: %+v (%v)", receipt, err)
			}
			due, err := store.ClaimAutomaticPromotionProofs(ctx, time.Now().Add(-time.Minute), time.Now().Add(time.Minute), 1)
			if err != nil || len(due) != 1 || due[0].AttemptID != receipt.AttemptID {
				t.Fatalf("restart recovery: %+v (%v)", due, err)
			}
		})
	}
}
