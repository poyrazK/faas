package state_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFirstGitActivationMem(t *testing.T) { firstGitActivationSuite(t, state.NewMemStore()) }
func TestFirstGitActivationPG(t *testing.T) {
	s, _ := pgStore(t)
	firstGitActivationSuite(t, s)
}

func firstGitActivationSuite(t *testing.T, s state.Store) {
	t.Helper()
	for _, outcome := range []string{api.FirstGitActivationWithdrawn, api.FirstGitActivationSuperseded} {
		t.Run(outcome, func(t *testing.T) {
			ctx := t.Context()
			activations := s.(state.FirstGitActivationStore)
			reviews := s.(state.ReleaseReviewStore)
			acct, err := s.CreateAccount(ctx, uuid.NewString()+"@first-activation.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{
				AccountID: acct.ID, Slug: "first-activation-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60, Visibility: api.AppVisibilityInternal,
			})
			if err != nil {
				t.Fatal(err)
			}
			create := func(kind state.DeploymentKind, stages []byte) state.Deployment {
				t.Helper()
				d, err := s.CreateDeployment(ctx, state.Deployment{
					AppID: app.ID, Kind: kind, Scope: api.DefaultEnvScope, Status: state.DeployPending,
					TrafficPercentExplicit: true, CommitSHA: strings.Repeat("a", 40), StageState: stages,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SetDeploymentRootfs(ctx, d.ID, "/test/"+d.ID, "test/"+d.ID, 4096); err != nil {
					t.Fatal(err)
				}
				if err := s.UpdateDeploymentStatus(ctx, d.ID, state.DeployLive, ""); err != nil {
					t.Fatal(err)
				}
				return d
			}
			previewID := uuid.NewString()
			stage, _ := json.Marshal(state.StageState{FirstGitProductionPreviewID: previewID})
			candidate := create(state.DeploymentKindGitHub, stage)
			_, err = s.(state.FirstGitProductionVerificationStore).RecordFirstGitProductionVerification(ctx, acct.ID, app.ID, previewID, api.PreviewVerificationResponse{
				DeploymentID: candidate.ID, CommitSHA: candidate.CommitSHA, RootSlug: app.Slug,
				CheckedPath: "/ready", HTTPStatus: 200, Verified: true, CheckedAt: time.Now().UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			target := state.FirstGitActivationTarget{
				AppID: app.ID, AppSlug: app.Slug, AccountID: acct.ID, DeploymentID: candidate.ID,
				CommitSHA: candidate.CommitSHA, Path: "/ready", URL: "https://" + app.Slug + ".apps.example.test/ready",
			}
			review, err := reviews.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
			if err != nil {
				t.Fatal(err)
			}
			stale := review
			stale.ConfigurationHash = strings.Repeat("b", 64)
			if _, err := activations.ActivateFirstGitProduction(ctx, target, stale); !errors.Is(err, state.ErrReleaseReviewChanged) {
				t.Fatalf("stale activation review: %v", err)
			}
			var wg sync.WaitGroup
			results := make(chan error, 2)
			for range 2 {
				wg.Go(func() {
					_, err := activations.ActivateFirstGitProduction(ctx, target, review)
					results <- err
				})
			}
			wg.Wait()
			close(results)
			writes := 0
			for err := range results {
				if err == nil {
					writes++
				} else if !errors.Is(err, state.ErrReleaseReviewChanged) {
					t.Fatalf("competing activation returned %v", err)
				}
			}
			if writes != 1 {
				t.Fatalf("expected one activation write, got %d", writes)
			}
			d, err := s.DeploymentByID(ctx, candidate.ID)
			if err != nil || d.TrafficPercent != 100 {
				t.Fatalf("activation did not publish traffic: %v", err)
			}
			public, err := s.AppByID(ctx, app.ID)
			if err != nil || public.Visibility != api.AppVisibilityPublic {
				t.Fatalf("activation did not publish visibility: %v", err)
			}
			claims, err := activations.ClaimFirstGitActivations(ctx, 4)
			if err != nil || len(claims) != 1 || claims[0].Status != api.FirstGitActivationPending ||
				claims[0].FirstGitActivationTarget != target {
				t.Fatalf("durable activation claim: %v %+v", err, claims)
			}
			if again, err := activations.ClaimFirstGitActivations(ctx, 4); err != nil || len(again) != 0 {
				t.Fatalf("duplicate durable claim: %v %+v", err, again)
			}
			proof := api.PromotionServingVerification{
				Status: api.PromotionServingFailed, URL: target.URL, ExpectedDeploymentID: candidate.ID,
				ObservedDeploymentID: candidate.ID, CheckedAt: time.Now().UTC(), HTTPStatus: 503,
			}
			var other state.Deployment
			if outcome == api.FirstGitActivationSuperseded {
				other = create(state.DeploymentKindTarball, nil)
				if _, err := s.UpdateDeploymentTraffic(ctx, other.ID, 100, candidate.ID); err != nil {
					t.Fatal(err)
				}
			}
			got, err := activations.CompleteFirstGitActivation(ctx, claims[0], proof)
			if err != nil || got.Status != outcome {
				t.Fatalf("final activation outcome: %v %+v", err, got)
			}
			after, err := reviews.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
			if err != nil {
				t.Fatal(err)
			}
			d, err = s.DeploymentByID(ctx, candidate.ID)
			if err != nil || d.TrafficPercent != 0 {
				t.Fatalf("unexpected final candidate weight: %v", err)
			}
			saved, err := d.FirstGitActivation()
			if err != nil || saved.Status != outcome {
				t.Fatalf("outcome was not durable: %v %+v", err, saved)
			}
			app, err = s.AppByID(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch outcome {
			case api.FirstGitActivationWithdrawn:
				if len(after.ServingDeploymentIDs) != 0 || app.Visibility != api.AppVisibilityInternal || !d.TrafficPercentExplicit ||
					saved.Proof == nil || saved.Proof.HTTPStatus != 503 {
					t.Fatal("the failed release was not returned to private zero traffic")
				}
			case api.FirstGitActivationSuperseded:
				if len(after.ServingDeploymentIDs) != 1 || after.ServingDeploymentIDs[0] != other.ID || app.Visibility != api.AppVisibilityPublic {
					t.Fatal("recovery interfered with another release")
				}
			}
		})
	}
}

func TestFirstGitRestageExpiredPendingMem(t *testing.T) {
	firstGitRestageExpiredPending(t, state.NewMemStore())
}

func TestFirstGitRestageExpiredPendingPG(t *testing.T) {
	s, _ := pgStore(t)
	firstGitRestageExpiredPending(t, s)
}

func firstGitRestageExpiredPending(t *testing.T, s state.Store) {
	t.Helper()
	ctx := t.Context()
	acct, err := s.CreateAccount(ctx, uuid.NewString()+"@first-restage.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "first-restage-" + uuid.NewString()[:8],
		RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60, Visibility: api.AppVisibilityInternal})
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, false} {
		t.Run(map[bool]string{true: "current receipt", false: "expired receipt"}[active], func(t *testing.T) {
			deadline := time.Now().Add(-time.Hour)
			if active {
				deadline = time.Now().Add(time.Hour)
			}
			stages, err := json.Marshal(state.StageState{FirstGitProductionPreviewID: uuid.NewString(), FirstGitStageResumeUntil: &deadline})
			if err != nil {
				t.Fatal(err)
			}
			input := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub, Scope: api.DefaultEnvScope,
				Status: state.DeployPending, TrafficPercentExplicit: true, CommitSHA: strings.Repeat("a", 40), StageState: stages}
			prior, err := s.CreateDeployment(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			review, err := s.(state.ReleaseReviewStore).ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
			if err != nil {
				t.Fatal(err)
			}
			input.ExpectedReview = &review
			next, err := s.CreateDeployment(ctx, input)
			if active {
				if !errors.Is(err, state.ErrReleaseReviewChanged) {
					t.Fatalf("replaced a resumable stage: %v", err)
				}
				return
			}
			if err != nil || next.ID == prior.ID || next.TrafficPercent != 0 {
				t.Fatalf("failed to replace expired stage at zero traffic: %+v %v", next, err)
			}
			old, err := s.DeploymentByID(ctx, prior.ID)
			if err != nil || old.Status != state.DeploySuperseded || old.BuildID != "" {
				t.Fatalf("expired stage lost its history: %+v %v", old, err)
			}
			if _, err := s.CreateBuildWithID(ctx, uuid.NewString(), prior.ID, prior.Kind, 1, ""); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("an expired stage queued after replacement: %v", err)
			}
		})
	}
}
