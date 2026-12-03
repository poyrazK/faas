package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectMultipartGuardedMem(t *testing.T) {
	testObjectMultipartGuarded(t, state.NewMemStore())
}

func TestObjectMultipartGuardedPG(t *testing.T) {
	store, _, _ := pgStoreWithPool(t)
	testObjectMultipartGuarded(t, store)
}

func testObjectMultipartGuarded(t *testing.T, store accountingStore) {
	t.Helper()
	ctx := t.Context()
	bucket, _ := seedAccounting(t, store)
	admissions := store.(state.ObjectFixedMultipartAdmissionStore)
	uploads := store.(state.ObjectMultipartUploadStore)
	transfers := store.(state.ObjectMultipartTransferStore)
	policy := accountingPolicy()

	candidate := fixedMultipartCandidate(bucket, "guarded.bin")
	candidate.Metadata.IfMatch = `"original"`
	u, err := admissions.ReserveAdmittedObjectMultipartUpload(ctx, candidate, 100, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = uploads.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "start", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = uploads.ActivateObjectMultipartUpload(ctx, u.ID, "start", "native-upload"); err != nil {
		t.Fatal(err)
	}
	parts := []api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: `"part"`}}
	if _, err = uploads.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "unguarded", state.ObjectMultipartCompleting, parts, false); err == nil {
		t.Fatal("ordinary completion bypassed the bound condition")
	}
	u, err = uploads.GetObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID)
	if err != nil || u.State != state.ObjectMultipartActive || u.Metadata.IfMatch != `"original"` {
		t.Fatalf("could not recover bound session: %v, %v", u, err)
	}
	u.CompletionConditions.IfMatch = `"changed"`
	if _, err := transfers.PrepareObjectMultipartCompletion(ctx, u, "changed", u.SizeBytes, parts, policy); err == nil {
		t.Fatal("completion replaced the bound condition")
	}
	u.CompletionConditions = u.Metadata.WriteConditions()
	prepared, err := transfers.PrepareObjectMultipartCompletion(ctx, u, "original", u.SizeBytes, parts, policy)
	if err != nil || prepared.State != state.ObjectMultipartCompletingConditional || prepared.CompletionConditions != u.CompletionConditions {
		t.Fatalf("could not persist guarded completion: %v, %v", prepared, err)
	}
	if err = uploads.RetryObjectMultipartUpload(ctx, u.ID, "original", "temporary", time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second + 50*time.Millisecond)
	replayed, err := uploads.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, "retry", state.ObjectMultipartCompletingConditional, parts, false)
	if err != nil || replayed.CompletionConditions != u.CompletionConditions {
		t.Fatalf("completion replay dropped the bound condition: %v, %v", replayed, err)
	}
}
