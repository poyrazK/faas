package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCheckedRollbackHealthLedger(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, s state.Store) {
		ctx := t.Context()
		a, app, target, current := checkedRollbackFixture(t, s, false)
		checked := s.(state.CheckedRollbackStore)
		health := s.(state.RollbackHealthStore)
		policy := api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 30, StabilizeSeconds: 5, ConsecutiveSuccesses: 2}
		paths := []string{"/ready"}
		attempt := state.ContextWithCheckedRollbackAttempt(ctx, strings.ReplaceAll(uuid.NewString(), "-", ""))
		verified := state.WithRollbackHealth(attempt, policy, paths)
		paths[0] = "/changed"
		op, err := checked.CreateCheckedRollback(verified, a.ID, app.ID, target.ID, current.ID, "verify production")
		if err != nil || op.Verification == nil || op.Verification.Policy != policy || op.Verification.Current != nil || op.VerificationPaths[0] != "/ready" {
			t.Fatalf("admission %+v %v", op, err)
		}
		if _, err := checked.CreateCheckedRollback(verified, a.ID, app.ID, target.ID, current.ID, "verify production"); !errors.Is(err, state.ErrRollbackAttemptAccepted) {
			t.Fatalf("same verification request: %v", err)
		}
		if _, err := checked.CreateCheckedRollback(attempt, a.ID, app.ID, target.ID, current.ID, "verify production"); !errors.Is(err, state.ErrRollbackAttemptConflict) {
			t.Fatalf("dropped verification policy: %v", err)
		}
		if claims, err := health.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) != 0 {
			t.Fatalf("premature check %+v %v", claims, err)
		}
		if err := s.MarkDeploymentLive(ctx, target.ID); err != nil {
			t.Fatal(err)
		}
		ready, err := checked.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		committed, err := checked.CommitCheckedRollback(ctx, ready)
		if err != nil || committed.Status != "complete" || committed.Verification.Current == nil || committed.Verification.Current.Status != "checking" {
			t.Fatalf("commit %+v %v", committed, err)
		}
		claim := func() state.RollbackHealthClaim {
			t.Helper()
			claims, err := health.ClaimRollbackHealth(ctx, 1)
			if err != nil || len(claims) != 1 || claims[0].Operation.ID != op.ID || claims[0].AccountID != a.ID {
				t.Fatalf("claim %+v %v", claims, err)
			}
			return claims[0]
		}
		claimStarted := time.Now()
		first := claim()
		if !first.CheckingProbes() || first.LeaseUntil.Sub(claimStarted) >= 30*time.Second {
			t.Fatalf("initial probe lease can outlive the verification budget: %+v", first)
		}
		if claims, err := health.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) > 0 {
			t.Fatalf("claimed twice: %v %v", claims, err)
		}
		fail := *first.Operation.Verification.Current
		now := time.Now().UTC()
		fail.Status, fail.FinishedAt, fail.Code = "failed", &now, "health_http_error"
		fail.Probes = []api.DatabaseSwitchProbe{{
			Path: "/ready", Status: api.PromotionServingFailed, HTTPStatus: 503, ObservedDeploymentID: target.ID, CheckedAt: now,
		}}
		stale := first
		until, err := health.RenewRollbackHealthProbe(ctx, first)
		if err != nil || !until.After(first.LeaseUntil) {
			t.Fatalf("renewed lease: %v %v", until, err)
		}
		recovered, err := health.RenewRollbackHealthProbe(ctx, stale)
		if err != nil || recovered.Before(until) {
			t.Fatalf("retry after lost renewal reply: %v %v", recovered, err)
		}
		first.LeaseUntil = recovered
		other := first
		other.ProbeLeaseToken = uuid.NewString()
		if _, err := health.RenewRollbackHealthProbe(ctx, other); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("non-owner renewal %v", err)
		}
		if _, err := health.FinishRollbackHealth(ctx, stale, fail); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("stale lease %v", err)
		}
		failed, err := health.FinishRollbackHealth(ctx, first, fail)
		if err != nil || failed.Status != "complete" || failed.Verification.Current.Status != "failed" {
			t.Fatalf("record failure %+v %v", failed, err)
		}
		deliveries := s.(state.AppRollbackHealthDeliveryStore)
		observation, err := deliveries.ClaimAppRollbackHealth(ctx, time.Now().Add(time.Second))
		if err != nil || observation.Healthy || observation.Source != "rollback" ||
			uuid.MustParse(observation.DeploymentID) != uuid.MustParse(target.ID) ||
			!observation.ObservedAt.Truncate(time.Microsecond).Equal(now.Truncate(time.Microsecond)) {
			t.Fatalf("persisted failure evidence: %+v %v", observation, err)
		}
		if err := deliveries.AcknowledgeAppRollbackHealth(ctx, observation); err != nil {
			t.Fatal(err)
		}
		if _, err := health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, uuid.NewString()); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("stale attempt %v", err)
		}
		retry, err := health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID)
		if err != nil || retry.Verification.Current.ID == op.ID || len(retry.Verification.History) != 1 || retry.Verification.History[0].Code != fail.Code {
			t.Fatalf("retry %+v %v", retry, err)
		}
		if _, err := health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("duplicated retry %v", err)
		}
		if _, err := health.FinishRollbackHealth(ctx, first, fail); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("late previous run %v", err)
		}
		next := claim()
		run := *next.Operation.Verification.Current
		since := time.Now().UTC()
		run.Rounds, run.Successes, run.StableSince = 1, 1, &since
		run.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", CheckedAt: since, Status: api.PromotionServingVerified, HTTPStatus: 204, ObservedDeploymentID: target.ID}}
		if _, err := health.FinishRollbackHealth(ctx, next, run); err != nil {
			t.Fatal(err)
		}
		// The second worker must recover the first worker's durable streak.
		time.Sleep(api.DatabaseSwitchCheckInterval + 20*time.Millisecond)
		last := claim()
		run = *last.Operation.Verification.Current
		if run.Successes != 1 || run.StableSince == nil || run.ID != retry.Verification.Current.ID {
			t.Fatalf("lost streak %+v", run)
		}
		finish := time.Now().UTC()
		run.Status, run.FinishedAt, run.Successes, run.Rounds = "passed", &finish, 2, 2
		run.Probes[0].CheckedAt = finish
		run.Probes[0].ObservedDeploymentID = current.ID
		if _, err := health.FinishRollbackHealth(ctx, last, run); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("accepted wrong revision: %v", err)
		}
		run.Probes[0].ObservedDeploymentID = target.ID
		if _, err := health.FinishRollbackHealth(ctx, last, run); err != nil {
			t.Fatal(err)
		}
		final, err := checked.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
		if err != nil || !final.VerifiedProduction() || final.AuditID != committed.AuditID || !final.CompletedAt.Equal(*committed.CompletedAt) || len(final.Verification.History) != 1 {
			t.Fatalf("final %+v %v", final, err)
		}
		if _, err := health.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, run.ID); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("rechecked success: %v", err)
		}
		d, err := s.DeploymentByID(ctx, target.ID)
		if err != nil || d.TrafficPercent != 100 || d.Status != state.DeployLive {
			t.Fatalf("recheck changed routing: %v %v", d.Status, err)
		}
	})
}
