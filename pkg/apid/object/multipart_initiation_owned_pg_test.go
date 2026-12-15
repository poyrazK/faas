package object

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestOwnedMultipartInitiationCancellationPG(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	first := state.NewPgStore(pool)
	node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	const physical, key = "physical", "expired/key"
	if err := node.CreateBucket(physical); err != nil {
		t.Fatal(err)
	}
	native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
		Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(native)
	t.Cleanup(upstream.Close)
	policy := api.ObjectStoragePolicy{
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 3600,
	}
	registry := receiptRecoveryRegistry(t, policy, receiptRecoveryBackend(upstream.URL, false))
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	account, err := first.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := first.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "expired-initiation", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := first.ReserveObjectBucket(ctx, state.ObjectBucket{
		ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "assets", Scope: "default",
		PhysicalName: physical, Region: backend.Region, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
	}, api.DefaultObjectBucketsPerApp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = first.ClaimObjectBucket(ctx, account.ID, app.ID, bucket.ID, "create", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err = first.FinishObjectBucket(ctx, bucket.ID, "create", "ready"); err != nil {
		t.Fatal(err)
	}
	bucket.State = "ready"
	u, err := first.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: objectrecovery.NewID(), AccountID: account.ID, AppID: app.ID, BucketID: bucket.ID, Key: key, ExpiresAt: time.Now().Add(time.Hour),
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	original, err := first.ClaimObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID, "original", state.ObjectMultipartInitiating, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.DispatchObjectMultipartInitiation(ctx, original); err != nil {
		t.Fatal(err)
	}
	early := objectrecovery.MultipartInitiationProof{
		Version: 1, MultipartInitiation: objectrecovery.MultipartInitiation{ReceiptID: u.ID, Bucket: physical, Key: key},
		UploadID: objectmultipart.NativeUploadID(u.ID), Generation: uuid.NewString(), Status: objectrecovery.MultipartInitiationCancelled,
	}
	if err := first.ObserveRecoveredObjectMultipartInitiation(ctx, original, early); !errors.Is(err, state.ErrConflict) {
		t.Fatal("database accepted cancellation while the admission was live", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_storage_multipart_uploads SET expires_at=clock_timestamp(),lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	fence, err := first.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
	if err != nil || fence.Requests != 1 || fence.Multipart != 1 {
		t.Fatal("expected original initiation fence", fence, err)
	}
	restarted := state.NewPgStore(pool)
	worker := Service{Host: &storageControlHost{store: restarted, registry: registry, enabled: true}}
	if err := worker.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var dispatchToken, recoveryToken string
	if err := pool.QueryRow(ctx, `SELECT dispatch_token,recovery_token FROM object_multipart_initiation_dispatches WHERE multipart_upload_id=$1`, u.ID).Scan(&dispatchToken, &recoveryToken); err != nil ||
		dispatchToken != "original" || recoveryToken == "" || recoveryToken == dispatchToken {
		t.Fatal("cancellation did not preserve the original dispatch and fresh lease", dispatchToken, recoveryToken, err)
	}
	if err := worker.ReconcileObjectMultipartUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	got, err := restarted.GetObjectMultipartUpload(ctx, account.ID, app.ID, bucket.ID, u.ID)
	if err != nil || got.State != state.ObjectMultipartAborted || got.ProviderUploadID != early.UploadID {
		t.Fatal("cancelled initiation did not settle", got, err)
	}
	fence, err = restarted.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
	if err != nil || fence.Requests != 0 || fence.Multipart != 0 {
		t.Fatal("cancelled initiation retained its fence", fence, err)
	}
}
