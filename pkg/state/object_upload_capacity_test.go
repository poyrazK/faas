package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectBucketUploadCapacityMem(t *testing.T) {
	testBucketUploadCapacity(t, state.NewMemStore())
}

func TestObjectBucketUploadCapacityPG(t *testing.T) {
	store, _, _ := pgStoreWithPool(t)
	testBucketUploadCapacity(t, store)
}

func testBucketUploadCapacity(t *testing.T, store accountingStore) {
	t.Helper()
	ctx := t.Context()
	bucket, _ := seedAccounting(t, store)
	quota := store.(state.ObjectBucketUploadCapacityStore)
	policy := accountingPolicy()
	policy.MaxBucketBytes = 80
	now := time.Now().UTC()
	get := func(at time.Time) api.ObjectBucketUploadCapacity {
		t.Helper()
		capacity, err := quota.ObjectBucketUploadCapacity(ctx, bucket.AccountID, bucket.ID, policy, at)
		if err != nil || !capacity.Fresh || capacity.BillingScope != "account" || capacity.BucketAvailableBytes == nil || capacity.SharedAvailableBytes == nil {
			t.Fatalf("expected fresh quota: %+v, %v", capacity, err)
		}
		if capacity.InventoryBytes == nil || *capacity.InventoryBytes != 0 || capacity.InventoryObservedAt == nil || capacity.InventoryObservedAt.After(at) || capacity.BucketCapacityBytes == nil || capacity.MultipartReservedBytes == nil || capacity.FixedMultipartUploadBytes == nil {
			t.Fatalf("expected a recorded empty inventory and known reservations: %+v", capacity)
		}
		return capacity
	}
	if initial := get(now); *initial.BucketAvailableBytes != 80 || *initial.SharedAvailableBytes != 100 || initial.UnfinishedUploads != 0 || *initial.BucketCapacityBytes != 0 || *initial.MultipartReservedBytes != 0 || *initial.FixedMultipartUploadBytes != 0 {
		t.Fatalf("initial quota = %+v", initial)
	}

	admissions := store.(state.ObjectFixedMultipartAdmissionStore)
	candidate := fixedMultipartCandidate(bucket, "guarded-video")
	if _, err := admissions.ReserveAdmittedObjectMultipartUpload(ctx, candidate, 100, policy); err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC()
	if held := get(now); *held.BucketAvailableBytes != 75 || *held.SharedAvailableBytes != 95 || held.UnfinishedUploads != 1 || *held.BucketCapacityBytes != 5 || *held.MultipartReservedBytes != 0 || *held.FixedMultipartUploadBytes != 5 {
		t.Fatalf("fixed admission capacity = %d, bucket left = %d, shared left = %d, parts = %d, fixed size = %d, unfinished = %d", *held.BucketCapacityBytes, *held.BucketAvailableBytes, *held.SharedAvailableBytes, *held.MultipartReservedBytes, *held.FixedMultipartUploadBytes, held.UnfinishedUploads)
	}
	snapshot, err := store.ObjectUsage(ctx, bucket.AccountID, now)
	if err != nil || snapshot.Authorizations != 1 {
		t.Fatalf("capacity reads spent authorizations: %d, %v", snapshot.Authorizations, err)
	}
	failure := store.AdmitObjectURL(ctx, bucket.AccountID, bucket.ID, "another-key", 76, true, policy)
	var limit *state.ObjectStorageLimitError
	if !errors.Is(failure, state.ErrObjectCapacity) || !errors.As(failure, &limit) || limit.Kind != "bucket_bytes" || limit.Limit != 80 || limit.Observed != 81 {
		t.Fatalf("capacity preview disagrees with admission: %v", failure)
	}

	stale, err := quota.ObjectBucketUploadCapacity(ctx, bucket.AccountID, bucket.ID, policy, now.Add(2*time.Hour))
	if err != nil || stale.Fresh || stale.BucketAvailableBytes != nil || stale.SharedAvailableBytes != nil || stale.BucketCapacityBytes != nil || stale.UnfinishedUploads != 1 {
		t.Fatalf("stale snapshot exposed capacity: %+v, %v", stale, err)
	}
	if stale.InventoryBytes == nil || *stale.InventoryBytes != 0 || stale.InventoryObservedAt == nil || stale.MultipartReservedBytes == nil || *stale.MultipartReservedBytes != 0 || stale.FixedMultipartUploadBytes == nil || *stale.FixedMultipartUploadBytes != 5 {
		t.Fatalf("stale snapshot lost inventory or reservation history: %+v", stale)
	}
	sessions := store.(state.ObjectMultipartUploadStore)
	upload, err := sessions.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: uuid.NewString(), AccountID: bucket.AccountID, AppID: bucket.AppID, BucketID: bucket.ID,
		Key: "dynamic-upload", ExpiresAt: now.Add(time.Hour),
	}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sessions.ClaimObjectMultipartUpload(ctx, bucket.AccountID, bucket.AppID, bucket.ID, upload.ID, "initialise", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = sessions.ActivateObjectMultipartUpload(ctx, upload.ID, "initialise", "provider-upload"); err != nil {
		t.Fatal(err)
	}
	if err = store.(state.ObjectMultipartCapacityStore).AdmitObjectMultipartPart(ctx, bucket.AccountID, bucket.ID, upload.ID, 1, 3, 100, policy); err != nil {
		t.Fatal(err)
	}
	if combined := get(time.Now().UTC()); *combined.BucketCapacityBytes != 8 || *combined.BucketAvailableBytes != 72 || *combined.SharedAvailableBytes != 92 || combined.UnfinishedUploads != 2 || *combined.MultipartReservedBytes != 3 || *combined.FixedMultipartUploadBytes != 5 {
		t.Fatalf("combined capacity = %d, bucket left = %d, shared left = %d, parts = %d, fixed size = %d, unfinished = %d", *combined.BucketCapacityBytes, *combined.BucketAvailableBytes, *combined.SharedAvailableBytes, *combined.MultipartReservedBytes, *combined.FixedMultipartUploadBytes, combined.UnfinishedUploads)
	}
	if _, err = quota.ObjectBucketUploadCapacity(ctx, uuid.NewString(), bucket.ID, policy, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("quota crossed the bucket owner boundary: %v", err)
	}
}
