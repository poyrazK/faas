package managedpostgres

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSwitchRecoveryReservation(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		store := state.NewMemStore()
		account, err := store.CreateAccount(t.Context(), uuid.NewString()+"@test.example", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		exerciseSwitchReservation(t, NewMemoryStore(), store, account.ID)
	})
	t.Run("postgres", func(t *testing.T) {
		store, pool, _, account := postgresStoreFixture(t)
		exerciseSwitchReservation(t, store, state.NewPgStore(pool), account)
	})
}

func exerciseSwitchReservation(t *testing.T, store Store, catalog state.Store, account string) {
	t.Helper()
	ctx := t.Context()
	switches := catalog.(state.DatabaseSwitchStore)
	provider := &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true}
	limit := 1
	svc, err := NewService(testRegistry(t, provider, nil), store, ServiceOptions{
		ProvisioningEnabled: func() bool { return true }, MaxDatabasesPerAccount: func(context.Context, string) (int, error) { return limit, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := svc.Create(ctx, CreateRequest{AccountID: account, Name: "orders", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	point := source.CreatedAt.UTC().Add(time.Microsecond).Truncate(time.Microsecond)
	type attempt struct {
		sw   state.DatabaseSwitch
		plan SwitchRestorePlan
		err  error
	}
	makeAttempt := func(name string) attempt {
		t.Helper()
		app, err := catalog.CreateApp(ctx, state.App{Slug: "shop-" + uuid.NewString()[:8], AccountID: account, Status: state.AppActive, Type: state.AppTypeApp, RAMMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		dep, err := catalog.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeploySnapshotting, ImageDigest: "sha256:" + uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := svc.PreviewSwitchRestore(ctx, account, source.ID, name, point)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.CheckSwitchCapacity(ctx, &plan, 24*time.Hour); err != nil || plan.CapacityMode != "replacement" {
			t.Fatalf("check: %s %v", plan.CapacityMode, err)
		}
		return attempt{plan: plan, sw: state.DatabaseSwitch{AccountID: account, AppID: app.ID, Scope: "default", TargetName: name, SourceDatabaseID: source.ID,
			RestorePoint: point, TargetDeploymentID: dep.ID, UndoneDeploymentIDs: []string{dep.ID}, RequestedBy: "test", CreatedAt: time.Now().UTC()}}
	}
	attempts := []attempt{makeAttempt("orders-first"), makeAttempt("orders-second")}
	hash := strings.Repeat("d", 64)
	// Both operators saw the same last slot. Exactly one admission may own it.
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			a := &attempts[i]
			created, err := svc.ReserveSwitch(ctx, switches, a.sw, a.plan, hash, state.DatabaseSwitchReleaseReviewHash(nil))
			a.err = err
			if err == nil {
				a.sw = created
			}
		}()
	}
	close(start)
	wg.Wait()
	winner, loser := attempts[0], attempts[1]
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrQuotaExceeded) {
		t.Fatalf("admissions: %v / %v", winner.err, loser.err)
	}
	if provider.restoreCalls != 0 {
		t.Fatal("provider invoked before worker")
	}
	if got, err := switches.ListDatabaseSwitches(ctx, account, loser.sw.AppID, false, 10); err != nil || len(got) != 0 {
		t.Fatalf("losing switch visible: %+v, %v", got, err)
	}
	if _, err := svc.FindByName(ctx, account, loser.sw.TargetName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("losing target leaked: %v", err)
	}
	sw, err := switches.DatabaseSwitch(ctx, account, winner.sw.ID)
	if err != nil || sw.TargetDatabaseID == "" || sw.TargetDatabaseID != winner.sw.TargetDatabaseID {
		t.Fatalf("lost intent %+v: %v", sw, err)
	}
	r, err := store.(switchRecoveryStore).switchRecovery(ctx, sw.ID)
	if err != nil || r.TargetID != sw.TargetDatabaseID || r.Hash != hash || r.ResourceID != databaseDataResource(source) || !r.pending() {
		t.Fatalf("bad recovery %+v %v", r, err)
	}
	// Simulate a lost response between the provider completing and saving progress.
	if err := svc.CheckSwitchRecovery(ctx, sw); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckSwitchRecovery(ctx, sw); err != nil || provider.restoreCalls != 1 {
		t.Fatalf("replayed restore: %v, %d", err, provider.restoreCalls)
	}
	changed := sw
	changed.TargetDatabaseID = source.ID
	if err := svc.CheckSwitchRecovery(ctx, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted changed target: %v", err)
	}
	target, err := svc.Get(ctx, account, sw.TargetDatabaseID)
	if err != nil || target.State != StateReady || !target.RestoreSlotUntil.IsZero() {
		t.Fatalf("target: %v, %v", target.State, err)
	}
	if _, err := switches.RequestDatabaseSwitchCancel(ctx, account, sw.AppID, sw.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due, err := switches.ClaimDueDatabaseSwitches(ctx, "worker", now, now.Add(time.Minute), 1)
	if err != nil || len(due) != 1 {
		t.Fatalf("claim: %v %v", due, err)
	}
	sw = due[0]
	changed = sw
	changed.TargetDatabaseID = uuid.NewString()
	if _, err := switches.SaveDatabaseSwitch(ctx, changed, now); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("worker changed an approved target: %v", err)
	}
	sw.Phase, sw.FailureCode = state.DatabaseSwitchAborting, "cancelled"
	if _, err = switches.SaveDatabaseSwitch(ctx, sw, now); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseSwitchRecovery(ctx, sw); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseSwitchRecovery(ctx, sw); err != nil {
		t.Fatal(err)
	}
	if used, _, err := svc.DatabaseRoom(ctx, account); err != nil || used != 1 {
		t.Fatalf("quota after cancel: %d %v", used, err)
	}
	if current, err := svc.Get(ctx, account, source.ID); err != nil || current.State != StateReady {
		t.Fatalf("original affected: %v %v", current.State, err)
	}
	if provider.deleteCalls != 1 || provider.lastDelete.ResourceID != sw.TargetDatabaseID {
		t.Fatalf("unexpected cleanup: %d deletes, last was %s", provider.deleteCalls, provider.lastDelete.ResourceID)
	}

	// A matching copy created separately is adopted, never owned by cleanup.
	limit = 2
	existing, err := svc.Restore(ctx, RestoreDatabaseRequest{
		AccountID: account, SourceDatabaseID: source.ID, Name: loser.sw.TargetName, PointInTime: point, WithinLimit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	reuse, err := svc.PreviewSwitchRestore(ctx, account, source.ID, existing.Name, point)
	if err != nil || reuse.CapacityMode != "reuse" || reuse.ReusedDatabaseID != existing.ID {
		t.Fatalf("reuse preview: %v %v", reuse.CapacityMode, err)
	}
	adopted, err := svc.ReserveSwitch(ctx, switches, loser.sw, reuse, hash, state.DatabaseSwitchReleaseReviewHash(nil))
	if err != nil || adopted.TargetDatabaseID != existing.ID {
		t.Fatalf("adopt: %v %v", adopted.TargetDatabaseID, err)
	}
	if _, err := svc.PreviewSwitchRestore(ctx, account, source.ID, existing.Name, point); !errors.Is(err, ErrConflict) {
		t.Fatalf("reserved copy available to a second switch: %v", err)
	}
	adopted.Phase = state.DatabaseSwitchAborting
	if err := svc.ReleaseSwitchRecovery(ctx, adopted); err != nil {
		t.Fatal(err)
	}
	if current, err := svc.Get(ctx, account, existing.ID); err != nil || current.State != StateReady || provider.deleteCalls != 1 {
		t.Fatalf("adopted copy affected: %v %v", current.State, err)
	}
	if _, err := svc.PreviewSwitchRestore(ctx, account, source.ID, existing.Name, point); err != nil {
		t.Fatalf("released copy still reserved: %v", err)
	}
}

func TestSwitchRecoveryActivationIsAtomic(t *testing.T) {
	s, ps, c, live, node := activationFixture(t)
	ctx := t.Context()
	target, err := s.Get(ctx, c.AccountID, c.Target.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Attach a recovery intent to the fixture's staged, verified cutover.
	sw := state.DatabaseSwitch{ID: c.ID, AppID: c.AppID, AccountID: c.AccountID, Scope: c.Scope,
		SourceDatabaseID: c.Source.ID, TargetDatabaseID: c.Target.ID, TargetName: target.Name,
		RestorePoint: target.RestorePointInTime, TargetDeploymentID: live.ID, UndoneDeploymentIDs: []string{live.ID}}
	_, err = ps.CreateReservedDatabaseSwitch(ctx, sw, state.DatabaseSwitchReleaseReviewHash(nil), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO release_database_switch_recoveries
 (switch_id,subject_id,source_id,source_provider_id,source_resource_id,target_id,target_resource_id,restore_point,plan_hash,capacity_mode,grace_seconds)
 VALUES($1,$2,$3,$4,$5,$6,'',$7,$8,'replacement',3600)`, c.ID, c.AccountID, c.Source.ID, c.Source.ProviderResourceID,
			target.RestoreSourceResourceID, target.ID, target.RestorePointInTime, strings.Repeat("b", 64))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fence, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := CutoverActivation{AccountID: c.AccountID, CutoverID: c.ID, FencedAt: fence.FencedAt, LiveDeploymentID: live.ID, Now: time.Now().UTC().Truncate(time.Microsecond)}
	// Simulate a worker that reached activation with a lease from before the
	// compatibility migration. It must fail even if it skips the Go checks.
	_, err = s.catalog.Exec(ctx, "UPDATE managed_postgres_cutovers SET state='activated',verified_at=NULL WHERE id=$1", c.ID)
	var guard *pgconn.PgError
	if !errors.As(err, &guard) || guard.ConstraintName != "guard_reserved_database_switch_activation" {
		t.Fatalf("old writer could activate without finalizing recovery: %v", err)
	}
	// This fixture starts with live code. Record the same epoch that a real
	// DatabaseSwitch promotion writes in its traffic transaction.
	if _, err := s.catalog.Exec(ctx, "WITH live AS (UPDATE deployments SET rollout_completed_at=coalesce(rollout_completed_at,clock_timestamp()) WHERE id=$2 RETURNING greatest(promoted_at,rollout_completed_at) AS epoch) UPDATE release_database_switches SET release_promotion_epoch=live.epoch FROM live WHERE id=$1", sw.ID, live.ID); err != nil {
		t.Fatal(err)
	}
	// The binding transaction has marked the recovery active before it
	// discovers that the drain isn't finished. Both writes must roll back.
	_, err = s.ActivateCutover(ctx, a)
	activationBlockedWith(t, err, ActivationDrainIncomplete)
	if r, err := s.switchRecovery(ctx, c.ID); err != nil || !r.pending() {
		t.Fatalf("failed activation changed reservation: %+v %v", r, err)
	}
	plan, err := ps.ReserveManagedPostgresDrainPlan(ctx, c.ID, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range plan.Members {
		if m.BlockerCode != "parked_instance_unproven" {
			if err := ps.CompleteManagedPostgresDrain(ctx, m.Drain.Frame, cutoverDrainProof(m.Drain.Frame)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.ActivateCutover(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseRecovery(ctx, c.ID, a.Now); !errors.Is(err, ErrConflict) {
		t.Fatalf("released activated target: %v", err)
	}
	pairs, err := s.replacements(ctx, c.AccountID)
	if err != nil || len(pairs) != 1 || pairs[0].bound || !pairs[0].until.Equal(a.Now.Add(time.Hour)) {
		t.Fatalf("grace after activation: %+v %v", pairs, err)
	}
}

func TestSwitchRecoveryProtectsLiveCopy(t *testing.T) {
	f := newSlotFixture(t)
	original, copy := f.sourceAndCopy(t)
	copy.RestoreSlotUntil = time.Time{}
	now := *f.clock
	r := switchRecovery{ID: "test", Subject: original.AccountID, SourceID: original.ID, TargetID: copy.ID, Mode: "replacement", Grace: 3600}
	f.store.switchRecoveries = map[string]switchRecovery{r.ID: r}
	limits := api.ManagedPostgresPlanLimits{DatabasesMax: 1, DevelopmentAllowed: true}
	check := func(at time.Time, want string) {
		t.Helper()
		*f.clock = at
		databases := []Database{original, copy}
		got, err := f.service.PlanExcess(t.Context(), r.Subject, databases, limits)
		if err != nil || got[original.ID] != want || got[copy.ID] != "" {
			t.Fatalf("excess at %s: %v, %v", at, got, err)
		}
		sweep, err := recoveryPlanExcess(t.Context(), f.store, r.Subject, databases, limits, at)
		if err != nil || !maps.Equal(got, sweep) {
			t.Fatalf("quota sweep at %s disagreed with status: %v, %v", at, sweep, err)
		}
	}
	check(now, "")
	r.Activated = now
	f.store.switchRecoveries[r.ID] = r
	check(now.Add(59*time.Minute), "")
	check(now.Add(time.Hour), PlanExcessDatabaseLimit)
	copy.Spec.Class = ClassProduction
	if got, err := f.service.PlanExcess(t.Context(), r.Subject, []Database{original, copy}, limits); err != nil || got[copy.ID] == "" {
		t.Fatalf("recovery waived service class restrictions: %v, %v", got, err)
	}
	copy.Spec.Class = original.Spec.Class
	f.store.bindings["second-app"] = Binding{DatabaseID: original.ID, State: BindingStateReady}
	check(now.Add(24*time.Hour), "")
	copy.CreatedAt = original.CreatedAt.Add(-time.Second)
	check(now.Add(24*time.Hour), "")
}

func TestLegacySwitchClaimKeepsUnattributedCheckpointFenced(t *testing.T) {
	s, ps, c, live, node := activationFixture(t)
	ctx := t.Context()
	target, err := s.Get(ctx, c.AccountID, c.Target.ID)
	if err != nil {
		t.Fatal(err)
	}
	fence, err := s.FenceCutoverAdmission(ctx, c.AccountID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := fence.FencedAt.Add(2 * time.Second)
	sw, err := ps.CreateDatabaseSwitch(ctx, state.DatabaseSwitch{
		ID: c.ID, AppID: c.AppID, AccountID: c.AccountID, Scope: c.Scope,
		SourceDatabaseID: c.Source.ID, TargetName: target.Name, RestorePoint: target.RestorePointInTime,
		TargetDeploymentID: live.ID, UndoneDeploymentIDs: []string{live.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.catalog.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	epoch := func(at time.Time) {
		t.Helper()
		tx, err := s.catalog.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// Once fenced, only the current switch publisher can change the
		// serving epoch. Keep that guard enabled when seeding checkpoints.
		if _, err = tx.Exec(ctx, `SELECT set_config('faas.database_switch_publisher', coalesce(lease_token, ''), true)
			FROM release_database_switches WHERE id=$1`, sw.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, "UPDATE deployments SET promoted_at=$2,rollout_completed_at=$2 WHERE id=$1", live.ID, at); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	owns := func(want bool) {
		t.Helper()
		got, err := ps.OwnsDatabaseSwitchPromotion(ctx, sw)
		if err != nil || got != want {
			t.Fatalf("owns promotion = %v, %v; want %v", got, err, want)
		}
	}

	// Start with a checkpoint whose serving release predates the fence.
	epoch(fence.FencedAt.Add(-time.Second))
	exec(`UPDATE release_database_switches SET phase='switching',cutover_id=$1,
		target_database_id=$2,fenced_at=$3,release_switched_at=$4,
		lease_token='fixture-publisher',lease_until=clock_timestamp()+interval '5 minutes' WHERE id=$1`, sw.ID, c.Target.ID, fence.FencedAt, checkpoint)
	owns(false)

	// A serving epoch that started after the checkpoint cannot establish ownership.
	epoch(checkpoint.Add(time.Second))
	owns(false)

	// A serving epoch between the fence and the checkpoint is still ambiguous
	// when the legacy publisher did not record ownership.
	promotion := fence.FencedAt.Add(time.Second)
	epoch(promotion)
	exec("UPDATE release_database_switches SET lease_until=$2 WHERE id=$1", sw.ID, checkpoint)
	now := checkpoint.Add(2 * time.Second)
	claimed, err := ps.ClaimDueDatabaseSwitches(ctx, "new-worker", now, now.Add(time.Minute), 1)
	if err != nil || len(claimed) != 1 || claimed[0].ID != sw.ID {
		t.Fatalf("claim legacy switch: %+v %v", claimed, err)
	}
	owns(false)

	plan, err := ps.ReserveManagedPostgresDrainPlan(ctx, c.ID, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range plan.Members {
		if m.State != "parked" && m.BlockerCode != "parked_instance_unproven" {
			if err := ps.CompleteManagedPostgresDrain(ctx, m.Drain.Frame, cutoverDrainProof(m.Drain.Frame)); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := CutoverActivation{AccountID: c.AccountID, CutoverID: c.ID, FencedAt: fence.FencedAt, LiveDeploymentID: live.ID, Now: now}
	_, err = s.ActivateCutover(ctx, a)
	activationBlockedWith(t, err, ActivationReleaseChanged)

	// Model a switch that recorded its own publication in the same transaction.
	exec("UPDATE release_database_switches SET release_promotion_epoch=$2 WHERE id=$1", sw.ID, promotion)
	owns(true)
	// The provider rechecks the exact epoch while it holds the app lock.
	epoch(checkpoint.Add(time.Second))
	_, err = s.ActivateCutover(ctx, a)
	activationBlockedWith(t, err, ActivationReleaseChanged)
	epoch(promotion)
	if _, err := s.ActivateCutover(ctx, a); err != nil {
		t.Fatal(err)
	}
}
