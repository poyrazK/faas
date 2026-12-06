//go:build !no_pg

package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSingleWriterReleaseStoreAndTrafficGuardPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, app, source := seedLiveDeploy(t, store, ctx, "writer-preview")
	p := state.SingleWriterReleasePin{Operation: uuid.NewString(), Account: account, App: app, Source: source, Target: uuid.NewString(),
		Database: uuid.NewString(), Binding: uuid.NewString(), Provider: "native", Dataset: uuid.NewString(), Fingerprint: strings.Repeat("a", 64),
		DatabaseGeneration: 1, BindingGeneration: 1}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,
		backend_id,backend_fingerprint,provider_resource_id,data_resource_id,state,desired_generation,observed_generation)
	VALUES($1,$2,'writer-db','eu',17,'development','single_zone',$3,$4,$5,$5,'ready',1,1)`, p.Database, account, p.Provider, p.Fingerprint, p.Dataset)
	exec(`INSERT INTO managed_postgres_bindings(id,account_id,database_id,app_id,scope,environment_key,access,state,provider_identity_id,credential_ref)
	VALUES($1,$2,$3,$4,'default','DATABASE_URL','read_write','ready','old-writer','original-ref')`, p.Binding, account, p.Database, app)
	if err := store.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: account, AppID: app, Scope: "default", Key: "DATABASE_URL", Ciphertext: []byte("old-sealed"),
		Kid: "fixture", ValueHash: "old-hash", ManagedPostgresBindingID: p.Binding, ManagedPostgresDatabaseID: p.Database,
		ManagedPostgresAccess: "read_write", ManagedCredentialRef: "original-ref", ManagedCredentialGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO deployments(id,app_id,status,kind,image_digest,rootfs_key,traffic_percent) VALUES($1,$2,'live','image','sha256:writer-fixture','writer-root',0)", p.Target, app)
	personal, err := store.AppByID(ctx, app)
	if err != nil || personal.OrgID == "" {
		t.Fatalf("expected normal personal app, got organization %q: %v", personal.OrgID, err)
	}
	reserve := func(pin state.SingleWriterReleasePin) func(state.SingleWriterCatalogQueryer) error {
		return func(tx state.SingleWriterCatalogQueryer) error {
			var id string
			return tx.QueryRow(ctx, `INSERT INTO single_writer_release_intents(id,app_id,database_id,phase,receipt)
 VALUES($1,$2,$3,'reserved','{}') RETURNING id::text`, pin.Operation, pin.App, pin.Database).Scan(&id)
		}
	}
	bad := p
	bad.Operation, bad.Source = uuid.NewString(), uuid.NewString()
	if _, err := store.ReserveAndFenceSingleWriterRelease(ctx, bad, reserve(bad)); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("invalid source reserved the lane: %v", err)
	}
	cancelled := p
	cancelled.Operation = uuid.NewString()
	if _, err := store.ReserveAndFenceSingleWriterRelease(ctx, cancelled, reserve(cancelled)); err != nil {
		t.Fatalf("reserve before cancellation: %v", err)
	}
	exec("UPDATE single_writer_release_intents SET phase='fenced' WHERE id=$1", cancelled.Operation)
	if err := store.CancelUnpreparedSingleWriterRelease(ctx, cancelled); err != nil {
		t.Fatalf("cancel rejected unprepared operation: %v", err)
	}
	stale := state.WithSingleWriterTrafficPreparation(ctx, cancelled)
	if _, err := store.UpdateDeploymentTraffic(stale, p.Target, 100, source); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("cancelled operation later changed traffic: %v", err)
	}
	if token, err := store.ReserveAndFenceSingleWriterRelease(ctx, p, reserve(p)); err != nil || token != p.Operation {
		t.Fatalf("fence: %s %v", token, err)
	}
	exec("UPDATE single_writer_release_intents SET phase='fenced' WHERE id=$1", p.Operation)
	if err := store.CheckSingleWriterPublicRoute(ctx, app, source); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("gateway fence: %v", err)
	}
	if _, err := store.RuntimeAppValuesForDeployment(ctx, account, app, p.Target); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("candidate boot before handoff: %v", err)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, p.Target, 100, source); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("normal traffic mutation bypassed gate: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE managed_postgres_bindings SET credential_generation=2 WHERE id=$1", p.Binding); err == nil {
		t.Fatal("normal rotation bypassed gate")
	}
	now := time.Now().UTC()
	secret := state.AppSecret{AccountID: account, AppID: app, Scope: "default", Key: "DATABASE_URL", Ciphertext: []byte("candidate-sealed"),
		Kid: "fixture", ValueHash: "new-hash", SecretClass: "persistent", SecretVersion: 1, DeliveryVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := store.DeliverSingleWriterRelease(ctx, p, secret); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("delivered before guarded traffic change: %v", err)
	}
	prepared := state.WithSingleWriterTrafficPreparation(ctx, p)
	if _, err := store.UpdateDeploymentTraffic(prepared, p.Target, 100, source); err != nil {
		t.Fatalf("guarded traffic CAS: %v", err)
	}
	if err := store.CancelUnpreparedSingleWriterRelease(ctx, p); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("cancelled a prepared operation: %v", err)
	}
	if err := store.CheckSingleWriterPublicRoute(ctx, app, p.Target); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("prepared target became public before retirement: %v", err)
	}
	if err := store.FinishSingleWriterRelease(ctx, p); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("finished without sealed credential: %v", err)
	}
	if err := store.DeliverSingleWriterRelease(ctx, p, secret); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishSingleWriterRelease(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckSingleWriterPublicRoute(ctx, app, p.Target); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckSingleWriterPublicRoute(ctx, app, source); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("old revision alias: %v", err)
	}
	if _, err := store.RuntimeAppValuesForDeployment(ctx, account, app, source); !errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
		t.Fatalf("old wake: %v", err)
	}
	values, err := store.RuntimeAppValuesForDeployment(ctx, account, app, p.Target)
	if err != nil || len(values.Secrets) != 1 || string(values.Secrets[0].Ciphertext) != "candidate-sealed" {
		t.Fatalf("target does not have its pinned credential: %v", err)
	}
	var shared []byte
	if err := pool.QueryRow(ctx, "SELECT ciphertext FROM app_secrets WHERE app_id=$1 AND key='DATABASE_URL'", app).Scan(&shared); err != nil || string(shared) != "old-sealed" {
		t.Fatalf("promotion must not change the app-wide credential: %v", err)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, source, 100, p.Target); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("old writer returned via ordinary rollback: %v", err)
	}
}
