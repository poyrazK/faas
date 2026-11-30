// adr: 1259
package managedpostgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/migrations"
)

func postgresVerificationFixture(t *testing.T) (*PostgresStore, Database, RestoreVerification) {
	t.Helper()
	store, _, ctx, account := postgresStoreFixture(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	source := postgresReadyDatabase(t, store, account, "verification-source", at)
	target, verification := postgresVerificationTarget(t, ctx, store, source, "verification-target", at, at.Add(-time.Minute))
	return store, target, verification
}

func postgresVerificationTarget(t *testing.T, ctx context.Context, store *PostgresStore, source Database, name string, at, point time.Time) (Database, RestoreVerification) {
	t.Helper()
	account := source.AccountID
	input := postgresTestDatabase(account, name, at)
	input.OrgID = source.OrgID
	input.RestoreSourceDatabaseID = source.ID
	input.RestoreSourceResourceID = databaseDataResource(source)
	input.RestorePointInTime = point
	target, _, err := store.Reserve(ctx, input, 100)
	if err != nil {
		t.Fatal(err)
	}
	target, err = store.Claim(ctx, account, target.ID, "verification-worker", StateProvisioning, at, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	target.ProviderResourceID = "project/" + name
	if err := store.RecordProviderResource(ctx, target.ID, target.LeaseToken, target.ProviderResourceID, at); err != nil {
		t.Fatal(err)
	}
	v := RestoreVerification{ProviderResourceID: target.ProviderResourceID, SourceResourceID: input.RestoreSourceResourceID,
		PointInTime: target.RestorePointInTime, Evidence: "neon-branch-v1|project|br-target|br-source|0/1E25788|2026-10-14T12:20:59Z|parent-data"}
	return target, v
}

func TestLatestPostgresRestoreVerificationReflectsCatalog(t *testing.T) {
	store, first, firstVerification := postgresVerificationFixture(t)
	ctx := t.Context()
	service := &Service{store: store}
	source, err := store.GetCustomerDatabase(ctx, first.AccountID, first.RestoreSourceDatabaseID)
	if err != nil {
		t.Fatal(err)
	}
	if got := service.ReadLatestRestoreVerification(ctx, source); got.Status != "no_evidence" || got.TargetDatabaseID != "" {
		t.Fatalf("before verification: %+v", got)
	}
	if err := store.RecordRestoreVerification(ctx, first, firstVerification); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	olderPoint := first.RestorePointInTime.Add(-time.Minute)
	latest, verification := postgresVerificationTarget(t, ctx, store, source, "later-verification", at, olderPoint)
	if err := store.RecordRestoreVerification(ctx, latest, verification); err != nil {
		t.Fatal(err)
	}
	recorded := service.ReadLatestRestoreVerification(ctx, source)
	if recorded.Status != "verified" || recorded.TargetDatabaseID != latest.ID || recorded.TargetState != string(StateProvisioning) ||
		recorded.PointInTime != olderPoint.UTC().Format(time.RFC3339Nano) || recorded.VerifiedAt == "" {
		t.Fatalf("latest verification ordered by recording time: %+v", recorded)
	}
	if err := store.RecordRestoreVerification(ctx, first, firstVerification); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishProvision(ctx, latest.ID, latest.LeaseToken, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimDelete(ctx, source.AccountID, latest.ID, "cleanup-worker", at.Add(2*time.Second), at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishDelete(ctx, latest.ID, "cleanup-worker", at.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	recorded.TargetState = string(StateDeleted)
	if got := service.ReadLatestRestoreVerification(ctx, source); got != recorded {
		t.Fatalf("verification after cleanup: %+v, want %+v", got, recorded)
	}
	outsideOrg := WithOwnership(ctx, "other-organization", "other-organization")
	if got := service.ReadLatestRestoreVerification(outsideOrg, source); got.Status != "unknown" || got.TargetDatabaseID != "" {
		t.Fatalf("verification escaped ownership scope: %+v", got)
	}
	if _, err := store.pool.Exec(ctx, "UPDATE managed_postgres_databases SET data_resource_id='new-data-resource' WHERE id=$1", source.ID); err != nil {
		t.Fatal(err)
	}
	if got := service.ReadLatestRestoreVerification(ctx, source); got.Status != "no_evidence" || got.TargetDatabaseID != "" {
		t.Fatalf("reported verification for previous source data identity: %+v", got)
	}
}

func TestPostgresRestoreVerificationIsDurableAndAppendOnce(t *testing.T) {
	store, target, v := postgresVerificationFixture(t)
	ctx := t.Context()
	if _, err := store.GetRestoreVerification(ctx, target.AccountID, target.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("verification before any was recorded: %v", err)
	}
	if err := store.RecordRestoreVerification(ctx, target, v); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewPostgresStore(store.pool)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restarted.GetRestoreVerification(ctx, target.AccountID, target.ID)
	if err != nil || !sameRestoreVerification(got, v) {
		t.Fatalf("restart verification: %+v %v", got, err)
	}
	if err := restarted.RecordRestoreVerification(ctx, target, v); err != nil {
		t.Fatalf("lost write acknowledgement replay: %v", err)
	}
	current, err := restarted.Get(ctx, target.AccountID, target.ID)
	if err != nil || current.State != StateProvisioning {
		t.Fatalf("verification changed the lifecycle: %+v %v", current, err)
	}
	for _, fault := range []string{"evidence", "point", "target", "source", "lease"} {
		t.Run(fault, func(t *testing.T) {
			changed, holder := v, target
			switch fault {
			case "evidence":
				changed.Evidence = strings.Replace(v.Evidence, "0/1E25788", "0/1E257A0", 1)
			case "point":
				changed.PointInTime = v.PointInTime.Add(time.Second)
			case "target":
				changed.ProviderResourceID = "project/br-substitute"
			case "source":
				changed.SourceResourceID = "project/br-foreign"
			case "lease":
				holder.LeaseToken = "stale-worker"
			}
			if err := restarted.RecordRestoreVerification(ctx, holder, changed); err == nil {
				t.Fatal("changed verification accepted")
			}
			got, err := restarted.GetRestoreVerification(ctx, target.AccountID, target.ID)
			if err != nil || !sameRestoreVerification(got, v) {
				t.Fatalf("verification replaced: %+v %v", got, err)
			}
		})
	}
}

func TestPostgresRestoreVerificationMigrationRetainsRecords(t *testing.T) {
	store, target, v := postgresVerificationFixture(t)
	ctx := t.Context()
	if err := store.RecordRestoreVerification(ctx, target, v); err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("20261014173402804_managed_postgres_restore_verifications.sql")
	if err != nil {
		t.Fatal(err)
	}
	sections := strings.SplitN(string(raw), "-- +goose Down", 2)
	for range 2 {
		if _, err := store.pool.Exec(ctx, sections[0]); err != nil {
			t.Fatalf("replay: %v", err)
		}
	}
	_, err = store.pool.Exec(ctx, sections[1])
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "managed_postgres_restore_verifications_retained" {
		t.Fatalf("rollback erased retained verifications: %v", err)
	}
	if got, err := store.GetRestoreVerification(ctx, target.AccountID, target.ID); err != nil || !sameRestoreVerification(got, v) {
		t.Fatalf("verification changed during replay/rollback: %+v %v", got, err)
	}
	// Final account erasure hard-deletes deleted database tombstones; a
	// verification must go with its row, never block GDPR deletion.
	var onDelete string
	if err := store.pool.QueryRow(ctx, `SELECT confdeltype::text FROM pg_constraint
		WHERE conrelid='managed_postgres_restore_verifications'::regclass AND confrelid='managed_postgres_databases'::regclass`).Scan(&onDelete); err != nil || onDelete != "c" {
		t.Fatalf("verification foreign key on delete = %q, want cascade: %v", onDelete, err)
	}
}
