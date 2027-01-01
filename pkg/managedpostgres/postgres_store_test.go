// adr: 462 — release delivery and migration rotation retirement fences.

package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func postgresStoreFixture(t *testing.T) (*PostgresStore, *pgxpool.Pool, context.Context, string) {
	t.Helper()
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	account, err := state.NewPgStore(pool).CreateAccount(ctx, uuid.NewString()+"@postgres-store.test", api.PlanPro)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	store, err := NewPostgresStore(pool)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}
	return store, pool, ctx, account.ID
}

func postgresTestDatabase(accountID, name string, at time.Time) Database {
	return Database{
		ID:                 uuid.NewString(),
		AccountID:          accountID,
		Name:               name,
		Spec:               testSpec(),
		BackendID:          "primary-a",
		BackendFingerprint: strings.Repeat("a", 64),
		State:              StateProvisioning,
		DesiredGeneration:  1,
		CreatedAt:          at,
		UpdatedAt:          at,
	}
}

func postgresReadyDatabase(t *testing.T, store *PostgresStore, accountID, name string, at time.Time) Database {
	t.Helper()
	return postgresReadyDatabaseCtx(context.Background(), t, store, accountID, name, at)
}

func postgresReadyDatabaseCtx(ctx context.Context, t *testing.T, store *PostgresStore, accountID, name string, at time.Time) Database {
	t.Helper()
	database, created, err := store.Reserve(ctx, postgresTestDatabase(accountID, name, at), 100)
	if err != nil || !created {
		t.Fatalf("reserve ready database: created=%v database=%+v err=%v", created, database, err)
	}
	claimed, err := store.Claim(ctx, accountID, database.ID, uuid.NewString(), StateProvisioning, at, at.Add(time.Minute))
	if err != nil {
		t.Fatalf("claim ready database: %v", err)
	}
	if err := store.RecordProviderResource(ctx, database.ID, claimed.LeaseToken, "provider-"+database.ID, at.Add(time.Second)); err != nil {
		t.Fatalf("record ready database: %v", err)
	}
	database, err = store.FinishProvision(ctx, database.ID, claimed.LeaseToken, at.Add(2*time.Second))
	if err != nil {
		t.Fatalf("finish ready database: %v", err)
	}
	return database
}

func TestPostgresStoreReservationIsIdempotentAndQuotaIsAtomic(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	at := time.Date(2026, 9, 5, 20, 0, 0, 0, time.UTC)
	firstInput := postgresTestDatabase(accountID, "assets", at)
	first, created, err := store.Reserve(ctx, firstInput, 3)
	if err != nil || !created {
		t.Fatalf("first reservation: created=%v database=%+v err=%v", created, first, err)
	}
	retryInput := postgresTestDatabase(accountID, "assets", at.Add(time.Second))
	retry, created, err := store.Reserve(ctx, retryInput, 3)
	if err != nil || created || retry.ID != first.ID {
		t.Fatalf("idempotent reservation: created=%v database=%+v err=%v", created, retry, err)
	}

	var quotaErrors atomic.Int32
	var unexpected atomic.Int32
	var wait sync.WaitGroup
	for i := 0; i < 12; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			_, _, reserveErr := store.Reserve(ctx, postgresTestDatabase(accountID, fmt.Sprintf("database-%02d", index), at.Add(time.Duration(index+2)*time.Second)), 3)
			switch {
			case reserveErr == nil:
			case errors.Is(reserveErr, ErrQuotaExceeded):
				quotaErrors.Add(1)
			default:
				unexpected.Add(1)
			}
		}(i)
	}
	wait.Wait()
	items, err := store.List(ctx, accountID)
	if err != nil || len(items) != 3 || quotaErrors.Load() != 10 || unexpected.Load() != 0 {
		t.Fatalf("quota race: items=%d quota_errors=%d unexpected=%d err=%v", len(items), quotaErrors.Load(), unexpected.Load(), err)
	}
	if _, err := store.Get(ctx, uuid.NewString(), first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant-scoped get = %v, want ErrNotFound", err)
	}
}

func TestPostgresStoreLeaseRecoveryRetryAndTombstone(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	start := time.Date(2026, 9, 5, 21, 0, 0, 0, time.UTC)
	input := postgresTestDatabase(accountID, "orders", start)
	database, created, err := store.Reserve(ctx, input, 3)
	if err != nil || !created {
		t.Fatalf("reserve: %+v %v %v", database, created, err)
	}
	if rows, err := store.Due(ctx, false, 20, start); err != nil || len(rows) != 0 {
		t.Fatalf("disabled provisioning was due: rows=%d err=%v", len(rows), err)
	}
	if rows, err := store.Due(ctx, true, 20, start); err != nil || len(rows) != 1 {
		t.Fatalf("provisioning not due: rows=%d err=%v", len(rows), err)
	}

	first, err := store.Claim(ctx, accountID, database.ID, "first-worker", StateProvisioning, start, start.Add(2*time.Minute))
	if err != nil || first.AttemptCount != 1 {
		t.Fatalf("first claim: %+v %v", first, err)
	}
	if _, err := store.Claim(ctx, accountID, database.ID, "contender", StateProvisioning, start, start.Add(2*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("concurrent claim = %v, want ErrConflict", err)
	}
	if err := store.RecordProviderResource(ctx, database.ID, first.LeaseToken, "provider-orders", start.Add(time.Second)); err != nil {
		t.Fatalf("record provider resource: %v", err)
	}

	afterCrash := start.Add(3 * time.Minute)
	rows, err := store.Due(ctx, true, 20, afterCrash)
	if err != nil || len(rows) != 1 || rows[0].ProviderResourceID != "provider-orders" {
		t.Fatalf("expired lease discovery: %+v %v", rows, err)
	}
	if _, err := store.FinishProvision(ctx, database.ID, first.LeaseToken, afterCrash); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired lease completion = %v, want ErrConflict", err)
	}
	recovered, err := store.Claim(ctx, accountID, database.ID, "recovered-worker", StateProvisioning, afterCrash, afterCrash.Add(2*time.Minute))
	if err != nil || recovered.AttemptCount != 2 || recovered.ProviderResourceID != "provider-orders" {
		t.Fatalf("recovery claim: %+v %v", recovered, err)
	}
	if _, err := store.FinishProvision(ctx, database.ID, first.LeaseToken, afterCrash); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale completion = %v, want ErrConflict", err)
	}
	if err := store.Release(ctx, database.ID, recovered.LeaseToken, StateProvisioning, "unavailable", afterCrash, afterCrash.Add(time.Minute)); err != nil {
		t.Fatalf("release with cooldown: %v", err)
	}
	if err := store.Release(ctx, database.ID, "wrong-worker", StateProvisioning, "provider password leaked", afterCrash, afterCrash.Add(time.Minute)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe error code = %v, want ErrInvalid", err)
	}
	if rows, err := store.Due(ctx, true, 20, afterCrash.Add(30*time.Second)); err != nil || len(rows) != 0 {
		t.Fatalf("cooldown ignored: rows=%d err=%v", len(rows), err)
	}

	thirdAt := afterCrash.Add(time.Minute)
	third, err := store.Claim(ctx, accountID, database.ID, "third-worker", StateProvisioning, thirdAt, thirdAt.Add(2*time.Minute))
	if err != nil || third.AttemptCount != 3 {
		t.Fatalf("third claim: %+v %v", third, err)
	}
	ready, err := store.FinishProvision(ctx, database.ID, third.LeaseToken, thirdAt.Add(time.Second))
	if err != nil || ready.State != StateReady || ready.AttemptCount != 0 || ready.ObservedGeneration != ready.DesiredGeneration {
		t.Fatalf("finish provision: %+v %v", ready, err)
	}

	deletingAt := thirdAt.Add(2 * time.Second)
	deleting, err := store.ClaimDelete(ctx, accountID, database.ID, "delete-worker", deletingAt, deletingAt.Add(2*time.Minute))
	if err != nil || deleting.AttemptCount != 1 {
		t.Fatalf("delete claim: %+v %v", deleting, err)
	}
	deleted, err := store.FinishDelete(ctx, database.ID, deleting.LeaseToken, deletingAt.Add(time.Second))
	if err != nil || deleted.State != StateDeleted || deleted.DeletedAt == nil {
		t.Fatalf("finish delete: %+v %v", deleted, err)
	}
	if listed, err := store.List(ctx, accountID); err != nil || len(listed) != 0 {
		t.Fatalf("tombstone listed: %+v %v", listed, err)
	}
	if tombstone, err := store.Get(ctx, accountID, database.ID); err != nil || tombstone.State != StateDeleted {
		t.Fatalf("tombstone unavailable for idempotency: %+v %v", tombstone, err)
	}
	replacement, created, err := store.Reserve(ctx, postgresTestDatabase(accountID, "orders", deletingAt.Add(2*time.Second)), 3)
	if err != nil || !created || replacement.ID == database.ID {
		t.Fatalf("name reuse: created=%v replacement=%+v err=%v", created, replacement, err)
	}
}

func TestPostgresStoreClaimDeleteRejectsActiveBinding(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	app, err := state.NewPgStore(pool).CreateApp(ctx, state.App{
		AccountID: accountID,
		Slug:      "delete-fence-" + uuid.NewString(),
		Type:      state.AppTypeApp,
		RAMMB:     256,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	start := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	database := postgresReadyDatabase(t, store, accountID, "delete-fence", start)
	if _, created, err := store.ReserveBinding(ctx, testBinding(accountID, database.ID, app.ID, uuid.NewString(), start.Add(3*time.Second))); err != nil || !created {
		t.Fatalf("reserve binding: created=%v err=%v", created, err)
	}
	if _, err := store.ClaimDelete(ctx, accountID, database.ID, "delete-worker", start.Add(4*time.Second), start.Add(time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim delete with active binding = %v, want ErrConflict", err)
	}
	current, err := store.Get(ctx, accountID, database.ID)
	if err != nil || current.State != StateReady || current.LeaseToken != "" {
		t.Fatalf("database changed after rejected delete: database=%+v err=%v", current, err)
	}
}

func TestPostgresStoreDeleteClaimSerializesBindingReservation(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	raceCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stateStore := state.NewPgStore(pool)
	start := time.Date(2026, 9, 22, 11, 0, 0, 0, time.UTC)
	for index := 0; index < 8; index++ {
		at := start.Add(time.Duration(index) * time.Minute)
		database := postgresReadyDatabase(t, store, accountID, fmt.Sprintf("binding-race-%02d", index), at)
		app, err := stateStore.CreateApp(raceCtx, state.App{
			AccountID: accountID,
			Slug:      fmt.Sprintf("binding-race-%02d-%s", index, uuid.NewString()),
			Type:      state.AppTypeApp,
			RAMMB:     256,
		})
		if err != nil {
			t.Fatalf("create app %d: %v", index, err)
		}
		binding := testBinding(accountID, database.ID, app.ID, uuid.NewString(), at.Add(3*time.Second))
		started := make(chan struct{})
		bindingResult := make(chan error, 1)
		deleteResult := make(chan error, 1)
		go func() {
			<-started
			_, _, reserveErr := store.ReserveBinding(raceCtx, binding)
			bindingResult <- reserveErr
		}()
		go func() {
			<-started
			_, claimErr := store.ClaimDelete(raceCtx, accountID, database.ID, uuid.NewString(), at.Add(4*time.Second), at.Add(time.Minute))
			deleteResult <- claimErr
		}()
		close(started)
		bindingErr, deleteErr := <-bindingResult, <-deleteResult
		if (bindingErr == nil) == (deleteErr == nil) {
			t.Fatalf("race %d must have exactly one winner: binding=%v delete=%v", index, bindingErr, deleteErr)
		}
		if bindingErr != nil && !errors.Is(bindingErr, ErrConflict) {
			t.Fatalf("race %d binding error = %v, want ErrConflict", index, bindingErr)
		}
		if deleteErr != nil && !errors.Is(deleteErr, ErrConflict) {
			t.Fatalf("race %d delete error = %v, want ErrConflict", index, deleteErr)
		}
		current, err := store.Get(raceCtx, accountID, database.ID)
		if err != nil {
			t.Fatalf("race %d get database: %v", index, err)
		}
		if bindingErr == nil && current.State != StateReady {
			t.Fatalf("race %d binding won with database state %s", index, current.State)
		}
		if deleteErr == nil && current.State != StateDeleting {
			t.Fatalf("race %d delete won with database state %s", index, current.State)
		}
	}
}

func TestPostgresStoreDeleteClaimSerializesRestoreReservation(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	raceCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Date(2026, 9, 22, 13, 0, 0, 0, time.UTC)
	for index := 0; index < 8; index++ {
		at := start.Add(time.Duration(index) * time.Minute)
		source := postgresReadyDatabase(t, store, accountID, fmt.Sprintf("restore-race-source-%02d", index), at)
		target := postgresTestDatabase(accountID, fmt.Sprintf("restore-race-target-%02d", index), at.Add(3*time.Second))
		target.RestoreSourceDatabaseID = source.ID
		target.RestoreSourceResourceID = source.ProviderResourceID
		target.RestorePointInTime = at.Add(-time.Hour)

		started := make(chan struct{})
		restoreResult := make(chan error, 1)
		deleteResult := make(chan error, 1)
		go func() {
			<-started
			_, _, reserveErr := store.Reserve(raceCtx, target, 100)
			restoreResult <- reserveErr
		}()
		go func() {
			<-started
			_, claimErr := store.ClaimDelete(raceCtx, accountID, source.ID, uuid.NewString(), at.Add(4*time.Second), at.Add(time.Minute))
			deleteResult <- claimErr
		}()
		close(started)
		// A restore copy no longer refuses the delete (ADR-20261103091657),
		// so the delete always wins; the lock still decides whether the
		// restore committed before it or saw the source deleting.
		restoreErr, deleteErr := <-restoreResult, <-deleteResult
		if deleteErr != nil {
			t.Fatalf("race %d delete error = %v", index, deleteErr)
		}
		if restoreErr != nil && !errors.Is(restoreErr, ErrConflict) {
			t.Fatalf("race %d restore error = %v, want ErrConflict", index, restoreErr)
		}
		current, err := store.Get(raceCtx, accountID, source.ID)
		if err != nil || current.State != StateDeleting {
			t.Fatalf("race %d source = %s, %v; want deleting", index, current.State, err)
		}
		copies, err := store.HasRestoreCopies(raceCtx, source.ID)
		if err != nil || copies != (restoreErr == nil) {
			t.Fatalf("race %d copies = %v, %v with restore error %v", index, copies, err, restoreErr)
		}
	}
}

// adr: 20261103091657
func TestPostgresStoreKeptSourceFreesItsDatabase(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	at := time.Date(2026, 9, 22, 14, 0, 0, 0, time.UTC)
	source := postgresReadyDatabase(t, store, accountID, "kept-source", at)
	copyDatabase := postgresTestDatabase(accountID, "kept-copy", at.Add(time.Second))
	copyDatabase.RestoreSourceDatabaseID = source.ID
	copyDatabase.RestoreSourceResourceID = source.ProviderResourceID
	copyDatabase.RestorePointInTime = at.Add(-time.Hour)
	if _, _, err := store.Reserve(ctx, copyDatabase, 100); err != nil {
		t.Fatal(err)
	}
	if count, err := store.CountSubjectDatabases(ctx, accountID); err != nil || count != 2 {
		t.Fatalf("count before the delete = %d, %v; want 2", count, err)
	}
	purgeAfter := at.Add(7 * 24 * time.Hour)
	if _, err := store.ClaimScheduledDelete(ctx, accountID, source.ID, uuid.NewString(), at.Add(2*time.Second), at.Add(time.Minute), purgeAfter); err != nil {
		t.Fatalf("a source with a copy refused its scheduled delete: %v", err)
	}
	if count, err := store.CountSubjectDatabases(ctx, accountID); err != nil || count != 2 {
		t.Fatalf("count during the undo window = %d, %v; want 2", count, err)
	}
	if _, err := store.ClaimDelete(ctx, accountID, source.ID, uuid.NewString(), purgeAfter, purgeAfter.Add(time.Minute)); err != nil {
		t.Fatalf("purge claim: %v", err)
	}
	if count, err := store.CountSubjectDatabases(ctx, accountID); err != nil || count != 1 {
		t.Fatalf("count with the source kept = %d, %v; want 1", count, err)
	}
	if copies, err := store.HasRestoreCopies(ctx, source.ID); err != nil || !copies {
		t.Fatalf("copies = %v, %v; want true", copies, err)
	}
}

type concurrentReadyProvider struct {
	provisionCalls atomic.Int32
}

func (*concurrentReadyProvider) Capabilities() Capabilities { return testCapabilities() }

func (p *concurrentReadyProvider) Provision(_ context.Context, request ProvisionRequest) (ObservedDatabase, error) {
	p.provisionCalls.Add(1)
	return ObservedDatabase{
		ProviderResourceID: "upstream-" + request.ResourceID,
		Status:             ProviderStatusReady,
		Spec:               request.Spec,
	}, nil
}

func (p *concurrentReadyProvider) Restore(_ context.Context, request RestoreRequest) (ObservedDatabase, error) {
	p.provisionCalls.Add(1)
	return ObservedDatabase{ProviderResourceID: "restored-" + request.ResourceID, Status: ProviderStatusReady, Spec: request.Spec}, nil
}

func (*concurrentReadyProvider) Inspect(_ context.Context, providerResourceID string) (ObservedDatabase, error) {
	return ObservedDatabase{ProviderResourceID: providerResourceID, Status: ProviderStatusReady, Spec: testSpec()}, nil
}

func (*concurrentReadyProvider) Update(context.Context, UpdateRequest) (ObservedDatabase, error) {
	return ObservedDatabase{}, ErrUnsupported
}

func (*concurrentReadyProvider) Delete(context.Context, DeleteRequest) (DeleteResult, error) {
	return DeleteResult{Done: true}, nil
}

func (*concurrentReadyProvider) IssueCredentials(context.Context, CredentialRequest) (CredentialMaterial, error) {
	return CredentialMaterial{}, ErrUnsupported
}

func (*concurrentReadyProvider) RevokeCredentials(context.Context, CredentialRequest) error {
	return ErrUnsupported
}

func (*concurrentReadyProvider) Usage(_ context.Context, _ string, window UsageWindow) (Usage, error) {
	return Usage{Window: window}, nil
}

func TestPostgresStoreConcurrentReconcilersContactProviderOnce(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	provider := &concurrentReadyProvider{}
	registry := testRegistry(t, provider, nil)
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 5, 23, 0, 0, 0, time.UTC)
	input := postgresTestDatabase(accountID, "concurrent", now)
	input.BackendFingerprint = backend.Fingerprint
	database, created, err := store.Reserve(ctx, input, 3)
	if err != nil || !created {
		t.Fatalf("reserve: %+v %v %v", database, created, err)
	}

	service, err := NewService(registry, store, ServiceOptions{
		LeaseDuration:       2 * time.Minute,
		ProviderTimeout:     time.Second,
		PollInterval:        time.Second,
		ProvisioningEnabled: func() bool { return true },
		Now:                 func() time.Time { return now },
		NewID:               uuid.NewString,
		NewLeaseToken:       uuid.NewString,
	})
	if err != nil {
		t.Fatal(err)
	}
	newReconciler := func() *Reconciler {
		reconciler, reconcileErr := NewReconciler(service, ReconcilerOptions{
			Interval:            time.Second,
			Now:                 func() time.Time { return now },
			IncludeProvisioning: func() bool { return true },
		})
		if reconcileErr != nil {
			t.Fatal(reconcileErr)
		}
		return reconciler
	}

	results := make(chan error, 2)
	var wait sync.WaitGroup
	for _, reconciler := range []*Reconciler{newReconciler(), newReconciler()} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, sweepErr := reconciler.Sweep(ctx)
			if sweepErr != nil && !errors.Is(sweepErr, ErrConflict) {
				results <- sweepErr
			}
		}()
	}
	wait.Wait()
	close(results)
	for sweepErr := range results {
		t.Fatalf("sweep: %v", sweepErr)
	}
	if got := provider.provisionCalls.Load(); got != 1 {
		t.Fatalf("provider provision calls = %d, want 1", got)
	}
	ready, err := store.Get(ctx, accountID, database.ID)
	if err != nil || ready.State != StateReady {
		t.Fatalf("ready database: %+v %v", ready, err)
	}
}

func TestPostgresBindingStoreOwnsSecretTargetAndFencesLifecycle(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	stateStore := state.NewPgStore(pool)
	app, err := stateStore.CreateApp(ctx, state.App{
		AccountID: accountID,
		Slug:      "binding-" + uuid.NewString(),
		Type:      state.AppTypeApp,
		RAMMB:     256,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	deployment, err := stateStore.CreateDeployment(ctx, state.Deployment{
		AppID:       app.ID,
		Kind:        state.DeploymentKindImage,
		ImageDigest: "sha256:managed-postgres-binding-freshness",
		Scope:       "production", // testBinding's scope: this deployment reads the credential
	})
	if err != nil {
		t.Fatalf("create deployment: %v", err)
	}
	if err := stateStore.MarkDeploymentLive(ctx, deployment.ID); err != nil {
		t.Fatalf("mark deployment live: %v", err)
	}
	createSnapshots := func(label string) {
		t.Helper()
		for _, tier := range []string{state.SnapshotTierInit, state.SnapshotTierWarm} {
			if _, err := stateStore.CreateSnapshot(ctx, state.Snapshot{
				DeploymentID: deployment.ID,
				FCVersion:    "fc-test",
				MemBytes:     1024,
				DiskBytes:    512,
				StorageKey:   "managed-postgres-binding/" + label + "/" + tier,
				Tier:         tier,
			}); err != nil {
				t.Fatalf("create %s snapshot: %v", tier, err)
			}
		}
	}
	assertSnapshotsStale := func() {
		t.Helper()
		for _, tier := range []string{state.SnapshotTierInit, state.SnapshotTierWarm} {
			if _, err := stateStore.LatestSnapshotForTier(ctx, deployment.ID, tier); !errors.Is(err, state.ErrNotFound) {
				t.Errorf("%s snapshot remains restorable after managed secret change: %v", tier, err)
			}
		}
	}
	createSnapshots("before-create")
	start := time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC)
	database := postgresReadyDatabase(t, store, accountID, "binding-db", start)
	input := testBinding(accountID, database.ID, app.ID, uuid.NewString(), start.Add(3*time.Second))

	// A customer secret write and a binding reservation share one advisory
	// lock. Whichever transaction commits first owns the target; the other
	// must receive a stable conflict rather than overwriting it.
	startRace := make(chan struct{})
	secretResult := make(chan error, 1)
	bindResult := make(chan error, 1)
	go func() {
		<-startRace
		secretResult <- stateStore.UpsertAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey, []byte("customer-ciphertext"))
	}()
	go func() {
		<-startRace
		_, _, reserveErr := store.ReserveBinding(ctx, input)
		bindResult <- reserveErr
	}()
	close(startRace)
	secretErr, bindingErr := <-secretResult, <-bindResult
	if (secretErr == nil) == (bindingErr == nil) {
		t.Fatalf("exactly one target claimant must win: secret=%v binding=%v", secretErr, bindingErr)
	}
	if secretErr != nil && !errors.Is(secretErr, state.ErrConflict) {
		t.Fatalf("secret race error = %v, want state.ErrConflict", secretErr)
	}
	if bindingErr != nil && !errors.Is(bindingErr, ErrConflict) {
		t.Fatalf("binding race error = %v, want ErrConflict", bindingErr)
	}
	if secretErr == nil {
		if err := stateStore.DeleteAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey); err != nil {
			t.Fatalf("remove winning customer secret: %v", err)
		}
		if _, created, err := store.ReserveBinding(ctx, input); err != nil || !created {
			t.Fatalf("reserve after customer delete: created=%v err=%v", created, err)
		}
	}

	binding, err := store.GetBinding(ctx, accountID, input.ID)
	if err != nil {
		t.Fatalf("get binding: %v", err)
	}
	if _, created, err := store.ReserveBinding(ctx, testBinding(accountID, database.ID, app.ID, uuid.NewString(), start.Add(4*time.Second))); err != nil || created {
		t.Fatalf("idempotent target reservation: created=%v err=%v", created, err)
	}
	if err := stateStore.UpsertAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey, []byte("replacement")); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("customer overwrite of claimed target = %v, want state.ErrConflict", err)
	}

	claimAt := start.Add(5 * time.Second)
	claimed, err := store.ClaimBinding(ctx, accountID, binding.ID, "binding-worker", BindingStateProvisioning, claimAt, claimAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("claim binding: %v", err)
	}
	credentialRef := "managed-secret-" + binding.ID
	managedSecret := state.AppSecret{
		AccountID:                   accountID,
		AppID:                       app.ID,
		Scope:                       input.Scope,
		Key:                         input.EnvironmentKey,
		Ciphertext:                  []byte("managed-ciphertext"),
		Kid:                         "age1test",
		ManagedPostgresBindingID:    binding.ID,
		ManagedPostgresAccess:       string(binding.Access),
		ManagedCredentialRef:        credentialRef,
		ManagedCredentialGeneration: binding.CredentialGeneration,
	}
	if err := stateStore.PutManagedPostgresSecret(ctx, managedSecret); err != nil {
		t.Fatalf("insert managed secret: %v", err)
	}
	firstStamp, stamped, err := stateStore.AppRuntimeConfigChangedAt(ctx, app.ID)
	if err != nil || !stamped {
		t.Fatalf("managed secret create runtime stamp: %v %v %v", firstStamp, stamped, err)
	}
	assertSnapshotsStale()
	if err := stateStore.PutManagedPostgresSecret(ctx, managedSecret); err != nil {
		t.Fatalf("idempotent managed secret write: %v", err)
	}
	if retryStamp, _, err := stateStore.AppRuntimeConfigChangedAt(ctx, app.ID); err != nil || !retryStamp.Equal(firstStamp) {
		t.Fatalf("idempotent managed secret write moved runtime stamp from %v to %v: %v", firstStamp, retryStamp, err)
	}
	conflictingSecret := managedSecret
	conflictingSecret.ManagedCredentialRef = credentialRef + "-other"
	if err := stateStore.PutManagedPostgresSecret(ctx, conflictingSecret); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("same-generation credential replacement = %v, want state.ErrConflict", err)
	}
	if conflictStamp, _, err := stateStore.AppRuntimeConfigChangedAt(ctx, app.ID); err != nil || !conflictStamp.Equal(firstStamp) {
		t.Fatalf("conflicting managed secret write moved runtime stamp: %v (want %v), err=%v", conflictStamp, firstStamp, err)
	}
	ownedSecret, err := stateStore.GetAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey)
	if err != nil || ownedSecret.ManagedPostgresBindingID != binding.ID || ownedSecret.ManagedCredentialRef != credentialRef {
		t.Fatalf("managed secret ownership did not round-trip: secret=%+v err=%v", ownedSecret, err)
	}
	for name, list := range map[string]func() ([]state.AppSecret, error){
		"scope": func() ([]state.AppSecret, error) {
			return stateStore.ListAppSecretsInScope(ctx, accountID, app.ID, input.Scope)
		},
		"all": func() ([]state.AppSecret, error) {
			return stateStore.ListAllAppSecrets(ctx, accountID, app.ID)
		},
		"rekey": func() ([]state.AppSecret, error) {
			return stateStore.ListAppSecretsForRekey(ctx, 100, "")
		},
	} {
		secrets, listErr := list()
		if listErr != nil || len(secrets) != 1 || secrets[0].ManagedPostgresBindingID != binding.ID {
			t.Fatalf("%s managed ownership list: secrets=%+v err=%v", name, secrets, listErr)
		}
	}
	ready, err := store.FinishBindingProvision(ctx, binding.ID, claimed.LeaseToken, "provider-role-1", credentialRef, claimAt.Add(time.Second))
	if err != nil || ready.State != BindingStateReady || ready.CredentialRef != credentialRef {
		t.Fatalf("finish binding: binding=%+v err=%v", ready, err)
	}
	if err := stateStore.DeleteAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("customer delete of managed secret = %v, want state.ErrConflict", err)
	}
	if err := stateStore.ResealAppSecretWithKidAndValueHashInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey, "age1rotated", "0123456789abcdef", []byte("resealed")); err != nil {
		t.Fatalf("maintenance reseal of managed secret: %v", err)
	}

	createSnapshots("before-delete")
	time.Sleep(time.Millisecond)
	deleteAt := claimAt.Add(2 * time.Second)
	deleting, err := store.ClaimBinding(ctx, accountID, binding.ID, "delete-worker", BindingStateDeleting, deleteAt, deleteAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("claim binding delete: %v", err)
	}
	if _, err := store.FinishBindingDelete(ctx, binding.ID, deleting.LeaseToken, deleteAt.Add(time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete with managed secret present = %v, want ErrConflict", err)
	}
	if err := stateStore.DeleteManagedPostgresSecret(ctx, credentialRef); err != nil {
		t.Fatalf("delete managed secret: %v", err)
	}
	deleteStamp, stamped, err := stateStore.AppRuntimeConfigChangedAt(ctx, app.ID)
	if err != nil || !stamped || !deleteStamp.After(firstStamp) {
		t.Fatalf("managed secret delete runtime stamp: %v (previous %v), stamped=%v err=%v", deleteStamp, firstStamp, stamped, err)
	}
	assertSnapshotsStale()
	if err := stateStore.DeleteManagedPostgresSecret(ctx, credentialRef); err != nil {
		t.Fatalf("idempotent managed secret delete: %v", err)
	}
	if retryStamp, _, err := stateStore.AppRuntimeConfigChangedAt(ctx, app.ID); err != nil || !retryStamp.Equal(deleteStamp) {
		t.Fatalf("idempotent delete moved runtime stamp from %v to %v: %v", deleteStamp, retryStamp, err)
	}
	deleted, err := store.FinishBindingDelete(ctx, binding.ID, deleting.LeaseToken, deleteAt.Add(time.Second))
	if err != nil || deleted.State != BindingStateDeleted || deleted.DeletedAt == nil {
		t.Fatalf("finish binding delete: binding=%+v err=%v", deleted, err)
	}
	if err := stateStore.UpsertAppSecretInScope(ctx, accountID, app.ID, input.Scope, input.EnvironmentKey, []byte("customer-after-unbind")); err != nil {
		t.Fatalf("customer write after target release: %v", err)
	}
}

// ReserveBinding takes the target lock and then key-shares the app row. A
// customer secret write that locked the app row first deadlocked with it, so
// the write must wait on the target lock before locking the app.
func TestCustomerSecretWriteTakesTargetLockBeforeAppRow(t *testing.T) {
	_, pool, ctx, accountID := postgresStoreFixture(t)
	stateStore := state.NewPgStore(pool)
	app, err := stateStore.CreateApp(ctx, state.App{
		AccountID: accountID,
		Slug:      "target-order-" + uuid.NewString(),
		Type:      state.AppTypeApp,
		RAMMB:     256,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	target := testBinding(accountID, uuid.NewString(), app.ID, uuid.NewString(), time.Now())

	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin target holder: %v", err)
	}
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(managed_secret_target_lock_key($1, $2, $3))`,
		app.ID, target.Scope, target.EnvironmentKey); err != nil {
		t.Fatalf("hold target lock: %v", err)
	}

	written := make(chan error, 1)
	go func() {
		written <- stateStore.UpsertAppSecretInScope(ctx, accountID, app.ID, target.Scope, target.EnvironmentKey, []byte("customer-ciphertext"))
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks l JOIN pg_database d ON d.oid = l.database
			WHERE d.datname = current_database() AND l.locktype = 'advisory' AND NOT l.granted)`).Scan(&waiting); err != nil {
			t.Fatalf("read lock waits: %v", err)
		}
		if waiting {
			break
		}
		select {
		case err := <-written:
			t.Fatalf("secret write finished while the target lock was held: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("secret write never waited on the target lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The waiting write must not hold the app row: a binding reservation
	// queued behind it would need this key-share lock next.
	keyShare, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin key share: %v", err)
	}
	defer func() { _ = keyShare.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := keyShare.Exec(ctx, `SELECT id FROM apps WHERE id = $1 FOR KEY SHARE NOWAIT`, app.ID); err != nil {
		t.Fatalf("app row locked while the secret write waits on the target lock: %v", err)
	}
	if err := keyShare.Commit(ctx); err != nil {
		t.Fatalf("commit key share: %v", err)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatalf("release target lock: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("secret write after target release: %v", err)
	}
}

type postgresBindingCredentialSink struct {
	store *state.PgStore
}

func (s *postgresBindingCredentialSink) Put(ctx context.Context, binding Binding, _ CredentialMaterial) (string, error) {
	credentialRef := "integration-secret-" + binding.ID
	err := s.store.PutManagedPostgresSecret(ctx, state.AppSecret{
		AccountID:                   binding.AccountID,
		AppID:                       binding.AppID,
		Scope:                       binding.Scope,
		Key:                         binding.EnvironmentKey,
		Ciphertext:                  []byte("sealed-integration-credential"),
		Kid:                         "age1integration",
		ManagedPostgresBindingID:    binding.ID,
		ManagedPostgresAccess:       string(binding.Access),
		ManagedCredentialRef:        credentialRef,
		ManagedCredentialGeneration: binding.CredentialGeneration,
	})
	return credentialRef, err
}

func (s *postgresBindingCredentialSink) Delete(ctx context.Context, binding Binding) error {
	credentialRef := binding.CredentialRef
	if credentialRef == "" {
		credentialRef = "integration-secret-" + binding.ID
	}
	return s.store.DeleteManagedPostgresSecret(ctx, credentialRef)
}

func TestPostgresBindingServiceCommitsSecretBeforeReadyAndRemovesItBeforeTombstone(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	stateStore := state.NewPgStore(pool)
	app, err := stateStore.CreateApp(ctx, state.App{
		AccountID: accountID,
		Slug:      "binding-service-" + uuid.NewString(),
		Type:      state.AppTypeApp,
		RAMMB:     256,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	provider := &bindingProvider{}
	provider.capabilities = testCapabilities()
	provider.capabilities.CredentialAccess = append(provider.capabilities.CredentialAccess, CredentialMigration)
	provider.material = bindingTestMaterial()
	registry := testRegistry(t, provider, func(config *Config) { config.ProvisioningEnabled = true })
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 6, 15, 0, 0, 0, time.UTC)
	databaseInput := postgresTestDatabase(accountID, "binding-service", now)
	databaseInput.BackendFingerprint = backend.Fingerprint
	database, created, err := store.Reserve(ctx, databaseInput, 3)
	if err != nil || !created {
		t.Fatalf("reserve database: created=%v database=%+v err=%v", created, database, err)
	}
	claimedDatabase, err := store.Claim(ctx, accountID, database.ID, uuid.NewString(), StateProvisioning, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordProviderResource(ctx, database.ID, claimedDatabase.LeaseToken, "provider-binding-service", now); err != nil {
		t.Fatal(err)
	}
	database, err = store.FinishProvision(ctx, database.ID, claimedDatabase.LeaseToken, now)
	if err != nil {
		t.Fatal(err)
	}

	service, err := NewBindingService(registry, store, store, &postgresBindingCredentialSink{store: stateStore}, BindingServiceOptions{
		LeaseDuration:       time.Minute,
		ProviderTimeout:     time.Second,
		ProvisioningEnabled: func() bool { return true },
		Now:                 func() time.Time { return now },
		NewID:               uuid.NewString,
		NewLeaseToken:       uuid.NewString,
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := service.Create(ctx, CreateBindingRequest{
		AccountID: accountID, DatabaseID: database.ID, AppID: app.ID,
		Scope: "default", EnvironmentKey: "MIGRATION_DATABASE_URL", Access: CredentialMigration,
	})
	if err != nil || binding.State != BindingStateReady || provider.issueCalls != 1 {
		t.Fatalf("create binding: binding=%+v issue_calls=%d err=%v", binding, provider.issueCalls, err)
	}
	secret, err := stateStore.GetAppSecretInScope(ctx, accountID, app.ID, binding.Scope, binding.EnvironmentKey)
	if err != nil || secret.ManagedPostgresBindingID != binding.ID || secret.ManagedCredentialRef != binding.CredentialRef {
		t.Fatalf("ready binding secret: secret=%+v err=%v", secret, err)
	}
	rows, err := stateStore.ListAppSecretsInScope(ctx, accountID, app.ID, binding.Scope)
	if err != nil || len(rows) != 1 || rows[0].ManagedPostgresAccess != "migration" {
		t.Fatalf("binding access projection = %+v, %v", rows, err)
	}
	// Access is canonical even if a caller supplies misleading sink metadata.
	if selected, err := state.SelectAppSecretsForDelivery(rows, nil, false); err != nil || len(selected) != 0 {
		t.Fatalf("serving migration selection = %+v, %v", selected, err)
	}
	dep, err := stateStore.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:migration-drain", Status: state.DeploySnapshotting, Scope: binding.Scope, ReleaseCommand: []string{"bin/migrate"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []state.DeploymentStatus{state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting} {
		if err := stateStore.UpdateDeploymentStatus(ctx, dep.ID, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := stateStore.SetDeploymentRootfs(ctx, dep.ID, "/tmp/migration.ext4", "apps/migration-drain/layer.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if _, err := stateStore.CreateSnapshot(ctx, state.Snapshot{DeploymentID: dep.ID, FCVersion: "fc-test", MemBytes: 1024, DiskBytes: 512, StorageKey: "managed-postgres/release-delivery", Tier: state.SnapshotTierInit}); err != nil {
		t.Fatal(err)
	}
	task, err := stateStore.CreateAppTask(ctx, state.CreateAppTaskParams{AccountID: accountID, AppID: app.ID, DeploymentID: dep.ID, Kind: state.AppTaskKindRelease, Command: []string{"bin/migrate"}})
	if err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC().Add(time.Second)
	claimed, err := stateStore.ClaimNextAppTask(ctx, "migration-test", now, time.Minute)
	if err != nil || claimed.ID != task.ID {
		t.Fatalf("claim release: %+v, %v", claimed, err)
	}
	rotated, err := service.Rotate(ctx, accountID, binding.ID)
	if err != nil || rotated.CredentialGeneration != 2 || rotated.RotationPreviousGeneration != 1 || rotated.RotationWakeID == "" || provider.revokeCalls != 0 {
		t.Fatalf("rotate binding: binding=%+v revoke_calls=%d err=%v", rotated, provider.revokeCalls, err)
	}
	secret, err = stateStore.GetAppSecretInScope(ctx, accountID, app.ID, binding.Scope, binding.EnvironmentKey)
	if err != nil || secret.ManagedCredentialGeneration != 2 {
		t.Fatalf("rotated binding secret: secret=%+v err=%v", secret, err)
	}
	// Replay the real rollout migration with affected rows and an old-binary
	// rotation. It must invalidate captured credentials and resume cleanup.
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET rotation_cleanup_ready=false WHERE id=$1`, binding.ID); err != nil {
		t.Fatal(err)
	}
	migration, err := migrations.FS.ReadFile("20261001123539479_managed_postgres_release_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(strings.Split(string(migration), "-- +goose StatementBegin")[1], "-- +goose StatementEnd")[0]
	for i := 0; i < 2; i++ {
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("rollout replay %d: %v", i, err)
		}
	}
	rotated, err = store.GetBinding(ctx, accountID, binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stateStore.LatestSnapshotForTier(ctx, dep.ID, state.SnapshotTierInit); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rollout kept captured migration credentials: %v", err)
	}
	now = time.Now().UTC().Add(5 * time.Second)
	if !rotated.RotationCleanupReady {
		t.Fatal("migration rotation still waits for a serving wake")
	}
	assertHeld := func() {
		t.Helper()
		if _, err := service.ReconcileRotationCleanup(ctx, accountID, binding.ID); !errors.Is(err, ErrConflict) || provider.revokeCalls != 0 {
			t.Fatalf("active release lost its old login: %v, revokes=%d", err, provider.revokeCalls)
		}
		due, err := store.DueBindings(ctx, true, 100, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range due {
			if item.ID == binding.ID {
				t.Fatal("active release entered retirement sweep")
			}
		}
	}
	assertHeld()
	now = now.Add(time.Second)
	if _, err := stateStore.MarkAppTaskRunning(ctx, task.ID, *claimed.LeaseToken, now); err != nil {
		t.Fatal(err)
	}
	assertHeld()
	exit := 0
	now = now.Add(time.Second)
	if _, err := stateStore.CompleteAppTask(ctx, state.CompleteAppTaskParams{ID: task.ID, LeaseToken: *claimed.LeaseToken, Status: state.AppTaskSucceeded, ExitCode: &exit, FinishedAt: now}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	retired, err := service.ReconcileRotationCleanup(ctx, accountID, binding.ID)
	if err != nil || retired.RotationPreviousGeneration != 0 || provider.revokeCalls != 1 {
		t.Fatalf("retire previous credential: binding=%+v revoke_calls=%d err=%v", retired, provider.revokeCalls, err)
	}
	binding = retired

	deleted, err := service.Delete(ctx, accountID, binding.ID)
	if err != nil || deleted.State != BindingStateDeleted || provider.revokeCalls != 2 {
		t.Fatalf("delete binding: binding=%+v revoke_calls=%d err=%v", deleted, provider.revokeCalls, err)
	}
	if _, err := stateStore.GetAppSecretInScope(ctx, accountID, app.ID, binding.Scope, binding.EnvironmentKey); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("secret survived binding tombstone: %v", err)
	}
}

// TestPostgresStoreListUsageDatabasesPagesByKeyset — the usage sweep pages
// with a (updated_at, id) cursor; every ready database must appear exactly
// once across pages, including rows that tie on updated_at.
func TestPostgresStoreListUsageDatabasesPagesByKeyset(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	base := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	want := map[string]bool{}
	for i := 0; i < 5; i++ {
		// i/2: pairs provision at the same instant and tie on updated_at.
		at := base.Add(time.Duration(i/2) * time.Minute)
		database := postgresReadyDatabase(t, store, accountID, fmt.Sprintf("orders-%d", i), at)
		want[database.ID] = true
	}
	seen := map[string]bool{}
	var after UsageDatabaseCursor
	for pages := 0; ; pages++ {
		if pages > len(want) {
			t.Fatalf("paging did not terminate; seen %d of %d", len(seen), len(want))
		}
		page, err := store.ListUsageDatabases(ctx, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, database := range page {
			if seen[database.ID] {
				t.Fatalf("database %s listed twice", database.ID)
			}
			seen[database.ID] = true
		}
		if len(page) < 2 {
			break
		}
		last := page[len(page)-1]
		after = UsageDatabaseCursor{UpdatedAt: last.UpdatedAt, ID: last.ID}
	}
	for id := range want {
		if !seen[id] {
			t.Errorf("ready database %s never listed", id)
		}
	}
}

// adr: 20261028103115 — the fleet totals count reservations and sum only the
// current UTC month's provider cost across every database.
func TestPostgresStoreFleetTotalsCountDatabasesAndMonthCost(t *testing.T) {
	store, pool, ctx, accountID := postgresStoreFixture(t)
	at := time.Date(2026, 9, 5, 20, 0, 0, 0, time.UTC)
	first := postgresReadyDatabase(t, store, accountID, "fleet-one", at)
	second := postgresReadyDatabase(t, store, accountID, "fleet-two", at)
	insert := func(database Database, from time.Time, cost int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_usage(account_id,database_id,backend_id,backend_fingerprint,window_from,window_to,observed_at,meter,quantity,cost_millicents)
			VALUES($1,$2,$3,$4,$5,$6,$6,'compute_unit_seconds',1,$7)`, accountID, database.ID, database.BackendID, database.BackendFingerprint, from, from.Add(time.Hour), cost); err != nil {
			t.Fatalf("insert usage: %v", err)
		}
	}
	month := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	insert(first, month.Add(-time.Hour), 10_000)
	insert(first, month, 300)
	insert(second, month.Add(48*time.Hour), 200)
	insert(second, month.AddDate(0, 1, 0), 7_000)
	totals, err := store.FleetTotals(ctx, at)
	if err != nil {
		t.Fatalf("FleetTotals: %v", err)
	}
	if totals.CostMillicents != 500 || totals.Databases < 2 {
		t.Fatalf("fleet totals = %+v, want this month's 500 millicents and both databases", totals)
	}
	if _, err := store.FleetTotals(ctx, time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero period = %v, want ErrInvalid", err)
	}
}
