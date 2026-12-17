package state_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDatabaseSwitchHealthRoundTrip(t *testing.T) {
	rollbackRegressionStores(t, func(t *testing.T, store state.Store) {
		ctx := t.Context()
		a, app, target, current := checkedRollbackFixture(t, store, false)
		switches := store.(state.DatabaseSwitchStore)
		now := time.Now().UTC().Truncate(time.Microsecond)
		sw, err := switches.CreateDatabaseSwitch(ctx, state.DatabaseSwitch{
			AccountID: a.ID, AppID: app.ID, Scope: "default", FromDeploymentID: current.ID, TargetDeploymentID: target.ID,
			UndoneDeploymentIDs: []string{current.ID}, SourceDatabaseID: uuid.NewString(), TargetName: "orders-before", RestorePoint: now.Add(-time.Hour), CreatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		checks := switches.ClaimDueDatabaseSwitchChecks
		steps := switches.ClaimDueDatabaseSwitchSteps
		claim := func(queue func(context.Context, string, time.Time, time.Time, int) ([]state.DatabaseSwitch, error)) state.DatabaseSwitch {
			t.Helper()
			rows, err := queue(ctx, uuid.NewString(), now, now.Add(time.Minute), 1)
			if err != nil || len(rows) != 1 || rows[0].ID != sw.ID {
				t.Fatalf("claim: %+v %v", rows, err)
			}
			return rows[0]
		}
		expectEmpty := func(queue func(context.Context, string, time.Time, time.Time, int) ([]state.DatabaseSwitch, error)) {
			t.Helper()
			if rows, err := queue(ctx, uuid.NewString(), now, now.Add(time.Minute), 1); err != nil || len(rows) != 0 {
				t.Fatalf("unexpected claim: %+v %v", rows, err)
			}
		}
		expectEmpty(checks)
		claimed := claim(steps)
		claimed.Phase, claimed.HealthStatus = state.DatabaseSwitchResuming, "checking"
		claimed.ReleaseSwitchedAt, claimed.ActivatedAt = &now, &now
		claimed.CutoverID, claimed.TargetDatabaseID = sw.ID, uuid.NewString()
		claimed.PhaseStartedAt = now
		if _, err := switches.SaveDatabaseSwitch(ctx, claimed, now); err != nil {
			t.Fatal(err)
		}
		checkGuard := func() {
			t.Helper()
			ids, err := switches.ReleasesUndoneByDatabaseSwitches(ctx, app.ID, "default")
			if err != nil || !slices.Equal(ids, []string{current.ID}) {
				t.Fatalf("guard: %v %v", ids, err)
			}
		}
		checkGuard()
		expectEmpty(steps)
		next := claim(checks)
		expectEmpty(checks)
		if next.HealthStatus != "checking" || !next.PhaseStartedAt.Equal(now) {
			t.Fatalf("lost check: %+v", next)
		}
		expires := *next.LeaseUntil
		extended := expires.Add(10 * time.Second)
		if err := switches.RenewDatabaseSwitchCheckLease(ctx, sw.ID, "other", now, extended); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("non-owner renewed the lease: %v", err)
		}
		if err := switches.RenewDatabaseSwitchCheckLease(ctx, sw.ID, next.LeaseToken, now, extended); err != nil {
			t.Fatalf("renew: %v", err)
		}
		now = expires
		expectEmpty(checks)
		now = extended
		if err := switches.RenewDatabaseSwitchCheckLease(ctx, sw.ID, next.LeaseToken, now, now.Add(time.Minute)); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("expired owner renewed the lease: %v", err)
		}
		next = claim(checks)
		next.Phase, next.HealthStatus, next.FinishedAt = state.DatabaseSwitchCompleted, "failed", &now
		next.FailureCode = "health_timeout"
		if _, err := switches.SaveDatabaseSwitch(ctx, next, now); err != nil {
			t.Fatal(err)
		}
		got, err := switches.DatabaseSwitch(ctx, a.ID, sw.ID)
		if err != nil || got.HealthStatus != "failed" || got.FailureCode != "health_timeout" || got.ActivatedAt == nil || got.FinishedAt == nil {
			t.Fatalf("health failure lost: %+v, %v", got, err)
		}
		checkGuard()
		rows, err := switches.ClaimDueDatabaseSwitches(ctx, "retry", now, now.Add(time.Minute), 1)
		if err != nil || len(rows) != 0 {
			t.Fatalf("terminal failure was reclaimable: %+v %v", rows, err)
		}
		verifier := store.(state.DatabaseSwitchVerificationStore)
		queued, err := verifier.QueueDatabaseSwitchVerification(ctx, got, now)
		if err != nil || !queued.RecheckingHealth() {
			t.Fatalf("queue: %+v %v", queued, err)
		}
		if _, err := verifier.QueueDatabaseSwitchVerification(ctx, got, now); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("stale queue: %v", err)
		}
		expectEmpty(steps)
		retry := claim(checks)
		if err := switches.RenewDatabaseSwitchCheckLease(ctx, sw.ID, retry.LeaseToken, now, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("renew manual recheck: %v", err)
		}
		run := retry.Verification.Current
		run.Rounds = 1
		run.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", HTTPStatus: 503, Status: "failed", CheckedAt: now, ObservedDeploymentID: target.ID}}
		run.LastFailure = &run.Probes[0]
		retry.RetryAt = now
		if _, err := switches.SaveDatabaseSwitch(ctx, retry, now); err != nil {
			t.Fatal(err)
		}
		run.Probes[0].Path = "/edited"
		retry = claim(checks)
		run = retry.Verification.Current
		if run.Rounds != 1 || run.Probes[0].Path != "/ready" || run.LastFailure.HTTPStatus != 503 {
			t.Fatalf("persisted evidence: %+v", run)
		}
		run.Status, run.FinishedAt = "failed", &now
		run.Code = "health_http_error"
		saved, err := switches.SaveDatabaseSwitch(ctx, retry, now)
		if err != nil || saved.FailureCode != "health_timeout" || saved.WorkPending() {
			t.Fatalf("save retry: %+v %v", saved, err)
		}
		deliveries := store.(state.AppRollbackHealthDeliveryStore)
		delivery, err := deliveries.ClaimAppRollbackHealth(ctx, now)
		if err != nil || delivery.Healthy || delivery.Source != "database_switch" ||
			uuid.MustParse(delivery.DeploymentID) != uuid.MustParse(target.ID) || !delivery.ObservedAt.Equal(now) {
			t.Fatalf("persisted recheck evidence: %+v %v", delivery, err)
		}
		if _, err := deliveries.ClaimAppRollbackHealth(ctx, now); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("delivery was claimed twice: %v", err)
		}
		reclaimed, err := deliveries.ClaimAppRollbackHealth(ctx, delivery.LeaseUntil)
		if err != nil || reclaimed.ID != delivery.ID {
			t.Fatalf("delivery did not survive an unacknowledged lease: %+v %v", reclaimed, err)
		}
		if err := deliveries.AcknowledgeAppRollbackHealth(ctx, delivery); err != nil {
			t.Fatal(err)
		}
		reclaimed, err = deliveries.ClaimAppRollbackHealth(ctx, reclaimed.LeaseUntil)
		if err != nil || reclaimed.ID != delivery.ID {
			t.Fatalf("stale acknowledgment removed the new claim: %+v %v", reclaimed, err)
		}
		if err := deliveries.AcknowledgeAppRollbackHealth(ctx, reclaimed); err != nil {
			t.Fatal(err)
		}
		again, err := verifier.QueueDatabaseSwitchVerification(ctx, saved, now)
		if err != nil || !again.RecheckingHealth() || len(again.Verification.History) != 2 {
			t.Fatalf("new recheck: %+v %v", again, err)
		}
		last := claim(checks)
		last.Verification.Current.Status, last.Verification.Current.FinishedAt = "passed", &now
		saved, err = switches.SaveDatabaseSwitch(ctx, last, now)
		if err != nil || saved.WorkPending() || saved.HealthStatus != "failed" || saved.Verification.Current.Status != "passed" || !saved.FinishedAt.Equal(*got.FinishedAt) {
			t.Fatalf("receipt changed: %+v %v", saved, err)
		}
		checkGuard()
	})
}
