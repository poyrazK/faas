//go:build !no_pg

// adr: 590
package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgObjectMultipartInitiationGuardsRollbackAndRestart(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	b, _ := seedAccounting(t, st)
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{ID: uuid.NewString(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, Key: "original", ExpiresAt: time.Now().Add(time.Hour)}, 100)
	if err != nil {
		t.Fatal(err)
	}
	u, err = st.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, "original", state.ObjectMultipartInitiating, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `UPDATE object_multipart_initiation_dispatches SET dispatched=true,dispatch_token='original' WHERE multipart_upload_id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if d, err := st.ReadObjectMultipartInitiation(ctx, u); err != nil || d.Dispatched {
		t.Fatal("rollback committed dispatch", d, err)
	}
	if err := st.DispatchObjectMultipartInitiation(ctx, u); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`DELETE FROM object_multipart_initiation_dispatches WHERE multipart_upload_id=$1`,
		`UPDATE object_multipart_initiation_dispatches SET dispatched=false,dispatch_token='' WHERE multipart_upload_id=$1`,
		`UPDATE object_multipart_initiation_dispatches SET dispatch_token='replacement' WHERE multipart_upload_id=$1`,
		`UPDATE object_storage_multipart_uploads SET state='active',provider_upload_id='unobserved' WHERE id=$1`,
		`UPDATE object_storage_multipart_uploads SET state='aborted' WHERE id=$1`,
		`UPDATE object_storage_multipart_uploads SET size_bytes=size_bytes+1 WHERE id=$1`,
		`UPDATE object_storage_multipart_uploads SET part_count=part_count+1 WHERE id=$1`,
	} {
		_, err := pool.Exec(ctx, query, u.ID)
		var pgerr *pgconn.PgError
		if !errors.As(err, &pgerr) || pgerr.Code != "23514" {
			t.Fatal("dispatch evidence rewrite escaped", query, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ObserveObjectMultipartInitiation(ctx, u, "native"); !errors.Is(err, state.ErrConflict) {
		t.Fatal("expired owner recorded reply", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET lease_until=$2 WHERE id=$1`, u.ID, u.LeaseUntil); err != nil {
		t.Fatal(err)
	}
	if err := st.ObserveObjectMultipartInitiation(ctx, u, "native-original"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_multipart_initiation_dispatches SET provider_upload_id='other' WHERE multipart_upload_id=$1`, u.ID); err == nil {
		t.Fatal("observed identity reassigned")
	}
	// A replacement owner resumes the positive reply, not the create request.
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	restarted := state.NewPgStore(pool)
	u, err = restarted.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, "replacement", state.ObjectMultipartInitiating, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	d, err := restarted.ReadObjectMultipartInitiation(ctx, u)
	if err != nil || !d.Dispatched || d.ProviderUploadID != "native-original" || d.DispatchToken != "original" {
		t.Fatal("restart lost original reply", d, err)
	}
	if err := restarted.ActivateObjectMultipartUpload(ctx, u.ID, u.LeaseToken, d.ProviderUploadID); err != nil {
		t.Fatal(err)
	}
}

func TestPgObjectMultipartInitiationRecoversWithCurrentLease(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	b, _ := seedAccounting(t, st)
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: uuid.NewString(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, Key: "original", ExpiresAt: time.Now().Add(time.Hour),
	}, 100)
	if err != nil {
		t.Fatal(err)
	}
	original, err := st.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, "first", state.ObjectMultipartInitiating, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DispatchObjectMultipartInitiation(ctx, original); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	replacement := state.NewPgStore(pool)
	current, err := replacement.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, "replacement", state.ObjectMultipartInitiating, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	proof := objectrecovery.MultipartInitiationProof{
		Version: 1, MultipartInitiation: objectrecovery.MultipartInitiation{ReceiptID: u.ID, Bucket: b.PhysicalName, Key: u.Key},
		UploadID: objectmultipart.NativeUploadID(u.ID), Generation: uuid.NewString(), Status: objectrecovery.MultipartInitiationExpired,
	}
	if err := st.ObserveRecoveredObjectMultipartInitiation(ctx, original, proof); !errors.Is(err, state.ErrConflict) {
		t.Fatal("superseded lease recorded proof", err)
	}
	wrong := proof
	wrong.Key = "other"
	if err := replacement.ObserveRecoveredObjectMultipartInitiation(ctx, current, wrong); !errors.Is(err, state.ErrConflict) {
		t.Fatal("wrong key recorded proof", err)
	}
	wrong = proof
	wrong.UploadID = objectmultipart.NativeUploadID(uuid.NewString())
	if err := replacement.ObserveRecoveredObjectMultipartInitiation(ctx, current, wrong); !errors.Is(err, state.ErrConflict) {
		t.Fatal("wrong receipt's native ID recorded proof", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_multipart_initiation_dispatches SET provider_upload_id=$2,recovery_token=$3 WHERE multipart_upload_id=$1`, u.ID, proof.UploadID, original.LeaseToken); err == nil {
		t.Fatal("database accepted a superseded recovery lease")
	}
	if err := replacement.ObserveRecoveredObjectMultipartInitiation(ctx, current, proof); err != nil {
		t.Fatal(err)
	}
	d, err := replacement.ReadObjectMultipartInitiation(ctx, current)
	if err != nil || !d.Dispatched || d.DispatchToken != original.LeaseToken || d.ProviderUploadID != proof.UploadID {
		t.Fatal("proof changed original dispatch evidence", d, err)
	}
	if err := replacement.ActivateObjectMultipartUpload(ctx, u.ID, current.LeaseToken, proof.UploadID); err != nil {
		t.Fatal(err)
	}
	got, err := replacement.GetObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID)
	if err != nil || got.State != state.ObjectMultipartActive || got.ProviderUploadID != proof.UploadID || got.ExpiresAt.After(time.Now()) {
		t.Fatal("recovered record did not preserve the node expiry", got, err)
	}
}

func TestPgObjectMultipartInitiationMigrationClassifiesExistingAsUncertain(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	b, _ := seedAccounting(t, st)
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{ID: uuid.NewString(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, Key: "legacy", ExpiresAt: time.Now().Add(time.Hour)}, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("20261007125239073_object_multipart_initiation_dispatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(raw), "-- +goose Down", 2)
	if _, err := pool.Exec(ctx, parts[1]); err == nil {
		t.Fatal("downgrade removed live dispatch evidence")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Only this isolated fixture bypasses the busy-down block to construct the
	// previous schema with a session whose native dispatch history is unknown.
	drops := strings.SplitN(parts[1], "-- +goose StatementEnd", 2)[1]
	if _, err := tx.Exec(ctx, drops); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, parts[0]); err != nil {
		t.Fatal(err)
	}
	var dispatched bool
	var token, providerID string
	if err := tx.QueryRow(ctx, `SELECT dispatched,dispatch_token,provider_upload_id FROM object_multipart_initiation_dispatches WHERE multipart_upload_id=$1`, u.ID).Scan(&dispatched, &token, &providerID); err != nil || !dispatched || token != "" || providerID != "" {
		t.Fatal("migration classified uncertain legacy as new", dispatched, token, providerID, err)
	}
}

func TestPgObjectMultipartInitiationMigrationRoundTrip(t *testing.T) {
	_, pool, ctx := pgStoreWithPool(t)
	raw, err := migrations.FS.ReadFile("20261007125239073_object_multipart_initiation_dispatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(raw), "-- +goose Down", 2)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	const shape = `SELECT jsonb_build_array((SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace=current_schema()::regnamespace AND proname='guard_object_multipart_initiation_dispatch'),(SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace=current_schema()::regnamespace AND proname='compose_object_multipart_initiation_dispatch'),(SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace=current_schema()::regnamespace AND proname='protect_object_multipart_initiation_result'),(SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE tgname='object_multipart_initiation_dispatch_guard'),(SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE tgname='object_multipart_initiation_dispatch_composition'),(SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE tgname='object_multipart_initiation_result_guard'))::text`
	// Undo the newer recovery guard in this transaction so both snapshots
	// exercise the same version of the initiation schema.
	recovery, err := migrations.FS.ReadFile("20261207152259070_owned_multipart_initiation_recovery.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, recoveryDown, ok := strings.Cut(string(recovery), "-- +goose Down")
	if !ok {
		t.Fatal("owned multipart recovery migration is missing its down section")
	}
	if _, err := tx.Exec(ctx, recoveryDown); err != nil {
		t.Fatalf("undo owned multipart recovery in round-trip fixture: %v", err)
	}
	var before, after string
	if err := tx.QueryRow(ctx, shape).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, parts[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, parts[0]); err != nil {
		t.Fatal(err)
	}
	// 20261019190114551 (#4882, applied online) later rewrites the dispatch guard to lock the
	// durable resource namespace instead of the account; reapply that rewrite
	// so the comparison covers only this migration's own round trip.
	if _, err := tx.Exec(ctx, `DO $$ DECLARE declaration text; BEGIN SELECT pg_get_functiondef(to_regprocedure('guard_object_multipart_initiation_dispatch()')) INTO declaration; EXECUTE replace(declaration,'FROM accounts ','FROM resource_namespaces '); END $$`); err != nil {
		t.Fatal(err)
	}
	reapplyObjectAccountNoKeyLocks(t, ctx, tx, "guard_object_multipart_initiation_dispatch")
	if err := tx.QueryRow(ctx, shape).Scan(&after); err != nil || before != after {
		t.Fatal("round trip changed initiation guards", err)
	}
}
