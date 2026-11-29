package state_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectMultipartResumeFingerprintMem(t *testing.T) {
	store := state.NewMemStore()
	testObjectMultipartResumeFingerprint(t, store, store)
}

func TestObjectMultipartResumeFingerprintPG(t *testing.T) {
	store, pool, _ := pgStoreWithPool(t)
	testObjectMultipartResumeFingerprint(t, store, state.NewPgStore(pool))
}

func testObjectMultipartResumeFingerprint(t *testing.T, store, reopened accountingStore) {
	t.Helper()
	ctx := t.Context()
	bucket, _ := seedAccounting(t, store)
	admissions := store.(state.ObjectFixedMultipartAdmissionStore)
	resume := reopened.(state.ObjectFixedMultipartAdmissionStore)
	policy := accountingPolicy()

	const key = "video.bin"
	fingerprint := strings.Repeat("a", 64)
	original := fixedMultipartCandidate(bucket, key)
	original.Metadata.ResumeFingerprint = fingerprint
	bound, err := admissions.ReserveAdmittedObjectMultipartUpload(ctx, original, 100, policy)
	if err != nil || bound.Metadata.ResumeFingerprint != fingerprint {
		t.Fatalf("persist file fingerprint: %v, %v", bound.Metadata, err)
	}

	for _, other := range []string{strings.Repeat("b", 64), ""} {
		candidate := fixedMultipartCandidate(bucket, key)
		candidate.Metadata.ResumeFingerprint = other
		if _, err := resume.ReserveAdmittedObjectMultipartUpload(ctx, candidate, 100, policy); !errors.Is(err, state.ErrObjectMultipartResumeMismatch) {
			t.Fatalf("expected a fingerprint mismatch, got %v", err)
		}
	}

	retry := fixedMultipartCandidate(bucket, key)
	retry.Metadata.ResumeFingerprint = fingerprint
	if got, err := resume.ReserveAdmittedObjectMultipartUpload(ctx, retry, 100, policy); err != nil || got.ID != bound.ID || got.Metadata.ResumeFingerprint != fingerprint {
		t.Fatalf("same file must reuse the bound session: %v, %v", got.ID, err)
	}
	fixedMultipartUsage(t, reopened, bucket, policy, 5, 1, 1)

	legacy := fixedMultipartCandidate(bucket, "legacy.bin")
	first, err := admissions.ReserveAdmittedObjectMultipartUpload(ctx, legacy, 100, policy)
	if err != nil {
		t.Fatal(err)
	}
	legacyRetry := fixedMultipartCandidate(bucket, legacy.Key)
	if got, err := resume.ReserveAdmittedObjectMultipartUpload(ctx, legacyRetry, 100, policy); err != nil || got.ID != first.ID {
		t.Fatalf("unchanged legacy client must reuse its unbound session: %v, %v", got.ID, err)
	}
	legacyRetry.Metadata.ResumeFingerprint = fingerprint
	if _, err := resume.ReserveAdmittedObjectMultipartUpload(ctx, legacyRetry, 100, policy); !errors.Is(err, state.ErrObjectMultipartResumeMismatch) {
		t.Fatalf("an existing legacy session must not acquire a fingerprint: %v", err)
	}
	fixedMultipartUsage(t, reopened, bucket, policy, 10, 2, 2)
}
