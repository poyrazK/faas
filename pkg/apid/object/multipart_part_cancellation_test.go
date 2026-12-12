package object

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type partCancellationClockFixture struct {
	MemStore *state.MemStore
	advance  time.Duration
}

func (s *partCancellationClockFixture) ListObjectMultipartPartRecovery(ctx context.Context, after string, limit int32) ([]state.ObjectMultipartPartRecoveryCandidate, error) {
	rows, err := s.MemStore.ListObjectMultipartPartRecovery(ctx, after, limit)
	// Project deadlines from the simulated state clock onto the node's
	// wall clock. PostgreSQL coverage uses the real deadline from the row.
	for i := range rows {
		rows[i].UnsafeUntil = rows[i].UnsafeUntil.Add(-s.advance)
	}
	return rows, err
}

func TestOwnedMultipartPartCancellationWorker(t *testing.T) {
	for _, tc := range []struct {
		name string
		copy bool
	}{{"upload", false}, {"copy", true}} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &partCancellationClockFixture{MemStore: state.NewMemStore()}
			testOwnedMultipartPartCancellationWorker(t, statetest.NewMem(fixture), tc.copy, func(string) {
				fixture.advance = 45 * time.Minute
				fixture.MemStore.SetClockForTest(func() time.Time { return time.Now().Add(fixture.advance) })
			})
		})
	}
}

func TestOwnedMultipartPartCancellationWorkerPG(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	testOwnedMultipartPartCancellationWorker(t, state.NewPgStore(pool), false, func(id string) {
		// Let time pass for this isolated fixture without altering the
		// production guard that pins an outstanding writer's deadline.
		ctx := t.Context()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if _, err := tx.Exec(ctx, `ALTER TABLE object_storage_multipart_part_grants DISABLE TRIGGER object_multipart_part_transfer_guard`); err != nil {
			t.Fatal(err)
		}
		if n, err := tx.Exec(ctx, `UPDATE object_storage_multipart_part_grants SET unsafe_until=clock_timestamp()-interval '1 second' WHERE upload_id=$1 AND part_number=1`, id); err != nil || n.RowsAffected() != 1 {
			t.Fatal("test fixture did not advance the transfer deadline", n, err)
		}
		if _, err := tx.Exec(ctx, `ALTER TABLE object_storage_multipart_part_grants ENABLE TRIGGER object_multipart_part_transfer_guard`); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func testOwnedMultipartPartCancellationWorker(t *testing.T, base state.Store, copyPart bool, expire func(string)) {
	t.Helper()
	store := base.(ownedPartRecoveryStore)
	ctx := t.Context()
	const physical, key = "physical", "cancel/key"
	node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	if err := node.CreateBucket(physical); err != nil {
		t.Fatal(err)
	}
	native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
		Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cancellations atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(objectrecovery.Query) == objectrecovery.CancelMultipartPart && cancellations.Add(1) == 1 {
			reply := httptest.NewRecorder()
			native.ServeHTTP(reply, r)
			if reply.Code != http.StatusOK {
				t.Errorf("cancellation did not commit: %d %s", reply.Code, reply.Body)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		native.ServeHTTP(w, r)
	}))
	t.Cleanup(upstream.Close)
	registry, bucket, policy := seedOwnedPartRecoveryBucket(t, store, upstream.URL, physical)
	receiptID, attempt := objectrecovery.NewID(), uuid.NewString()
	nativeUpload, err := node.CreateMultipart(physical, key, objectnode.MultipartOptions{
		Headers: http.Header{objectnode.MultipartMetadataHeader: {receiptID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	old, err := node.UploadPart(ctx, physical, key, nativeUpload.ID, 1, strings.NewReader("old"), 3, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sessions := store.(state.ObjectMultipartUploadStore)
	initiation := store.(state.ObjectMultipartInitiationStore)
	transfers := store.(state.ObjectMultipartTransferStore)
	parts := store.(state.ObjectMultipartPartRecoveryStore)
	u, err := sessions.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: receiptID, AccountID: bucket.AccountID, AppID: bucket.AppID, BucketID: bucket.ID, Key: key, ExpiresAt: time.Now().Add(time.Hour),
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	u, err = sessions.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "init", state.ObjectMultipartInitiating, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := initiation.DispatchObjectMultipartInitiation(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := initiation.ObserveObjectMultipartInitiation(ctx, u, nativeUpload.ID); err != nil {
		t.Fatal(err)
	}
	if err := sessions.ActivateObjectMultipartUpload(ctx, u.ID, u.LeaseToken, nativeUpload.ID); err != nil {
		t.Fatal(err)
	}
	if err := transfers.BeginObjectMultipartPart(ctx, bucket.AccountID, bucket.ID, u.ID, attempt, 1, 3, 100, policy); err != nil {
		t.Fatal(err)
	}
	var receipt state.ObjectBucketMutation
	var copySource *objectrecovery.MultipartPartCopySource
	if copyPart {
		const sourceKey = "source-key"
		source, putErr := node.Put(ctx, physical, sourceKey, strings.NewReader("new"), 3, objectnode.PutOptions{})
		if putErr != nil {
			t.Fatal(putErr)
		}
		copySource = &objectrecovery.MultipartPartCopySource{ObjectID: source.ID, Key: sourceKey, Size: 3}
		receipt, err = parts.DispatchObjectMultipartPartCopyMutation(ctx, bucket, u.ID, 1, attempt, state.ObjectMultipartPartCopyIntent{
			Schema: 1, SourceBucketID: bucket.ID, SourceBackendID: bucket.BackendID, SourceBackendFingerprint: bucket.BackendFingerprint,
			SourcePhysicalName: physical, SourceKey: sourceKey, SourceETag: source.ETag, SourceSize: 3, OwnedSourceID: source.ID,
			DestinationKey: key, ProviderUploadID: nativeUpload.ID, ExpectedSize: 3,
		})
	} else {
		receipt, err = parts.DispatchObjectMultipartPartPutMutation(ctx, bucket, u.ID, 1, attempt, state.ObjectMultipartPartPutIntent{
			Schema: 1, DestinationKey: key, ProviderUploadID: nativeUpload.ID, ExpectedSize: 3, OwnedNodeProof: true,
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := parts.FinishCancelledObjectMultipartPart(ctx, receipt); !errors.Is(err, state.ErrConflict) {
		t.Fatal("live writer settled before the transfer deadline", err)
	}
	host := &storageControlHost{store: base, registry: registry, enabled: true}
	worker := Service{Host: host}
	if _, err := worker.reconcileMultipartPartWrites(ctx, "", nil); err != nil || cancellations.Load() != 0 {
		t.Fatal("worker tried to cancel a live incomplete transfer", cancellations.Load(), err)
	}
	fence, err := store.AcquireObjectBucketWriteFence(ctx, bucket, uuid.NewString())
	if err != nil || fence.Requests != 2 {
		t.Fatal("expected original upload and part receipts", fence, err)
	}
	expire(u.ID)
	if _, err := worker.reconcileMultipartPartWrites(ctx, "", nil); err != nil {
		t.Fatal(err)
	}
	fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
	if err != nil || fence.Requests != 2 || cancellations.Load() != 1 {
		t.Fatal("missing cancellation reply dropped the write fence", fence, cancellations.Load(), err)
	}
	restarted := Service{Host: host}
	if _, err := restarted.reconcileMultipartPartWrites(ctx, "", nil); err != nil {
		t.Fatal(err)
	}
	fence, err = store.ReadObjectBucketWriteFence(ctx, bucket, fence.Token)
	if err != nil || fence.Requests != 1 || fence.Multipart != 1 || cancellations.Load() != 2 {
		t.Fatal("cancellation changed the wrong writer or parent", fence, cancellations.Load(), err)
	}
	if copyPart {
		_, err := node.UploadPart(ctx, physical, key, nativeUpload.ID, 1, strings.NewReader("new"), 3, objectnode.PutOptions{
			MultipartPartAttempt: attempt, MultipartCopySource: copySource,
		})
		if !errors.Is(err, objectnode.ErrReceiptReuse) {
			t.Fatal("expired copy could still publish after cancellation", err)
		}
	}
	listed, _, err := node.ListParts(physical, key, nativeUpload.ID, 0, 10)
	if err != nil || len(listed) != 1 || listed[0].Object.ID != old.Object.ID {
		t.Fatal("cancellation changed the older part", listed, err)
	}
	if err := store.ReleaseObjectBucketWriteFence(ctx, bucket, fence.Token); err != nil {
		t.Fatal(err)
	}
	if memory, ok := base.(*statetest.Mem); ok {
		// Account and inventory fixtures stay on wall time.
		memory.SetClockForTest(time.Now)
	}
	if err := transfers.BeginObjectMultipartPart(ctx, bucket.AccountID, bucket.ID, u.ID, uuid.NewString(), 1, 3, 100, policy); err != nil {
		t.Fatal("client could not retry the individual part", err)
	}
}
