package state_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectDownloadURLBatchMem(t *testing.T) {
	testObjectDownloadURLBatch(t, state.NewMemStore())
}

func TestObjectDownloadURLBatchPG(t *testing.T) {
	st, _ := pgStore(t)
	testObjectDownloadURLBatch(t, st)
}

func testObjectDownloadURLBatch(t *testing.T, st objectURLTestStore) {
	t.Helper()
	ctx := t.Context()
	bucket, _ := seedAccounting(t, st)
	batches := st.(state.ObjectDownloadURLBatchStore)
	claims := st.(state.ObjectURLDownloadClaimStore)
	policy := accountingPolicy()
	policy.MaxMonthlyAuthorizations = 2
	batch := newTestDownloadURLBatch(t, bucket, 8)
	if issued, err := batches.IssueObjectDownloadURLBatch(ctx, batch, policy); err != nil || issued != 2 {
		t.Fatalf("authorization-limited prefix: %d, %v", issued, err)
	}
	for i, c := range batch {
		saved, _, err := st.ResolveObjectS3Credential(ctx, c.AccessKeyID)
		if i < 2 {
			if err != nil || saved.URL == nil || !saved.URL.SingleUseDownload || *saved.URL.Request.PartNumber != int32(i+1) {
				t.Fatalf("grant %d lost its part authority: %v", i+1, err)
			}
			if err := claims.ClaimObjectURLDownload(ctx, c.ID, time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := claims.FinishObjectURLDownload(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("unissued grant %d resolved: %v", i+1, err)
		}
	}
	next := newTestDownloadURLBatch(t, bucket, 1)
	if issued, err := batches.IssueObjectDownloadURLBatch(ctx, next, policy); issued != 0 || !errors.Is(err, state.ErrObjectBudget) {
		t.Fatalf("exhausted authorization budget: %d, %v", issued, err)
	}
	usage, err := st.ObjectUsage(ctx, bucket.AccountID, time.Now())
	if err != nil || usage.Authorizations != 2 {
		t.Fatalf("charged %d authorizations, want 2: %v", usage.Authorizations, err)
	}

	policy.MaxMonthlyAuthorizations = 5000
	for remaining := api.MaxObjectURLCapabilitiesPerBucket - 2; remaining > 0; {
		size := min(remaining, api.MaxObjectDownloadPartBatch)
		batch := newTestDownloadURLBatch(t, bucket, size)
		if issued, err := batches.IssueObjectDownloadURLBatch(ctx, batch, policy); err != nil || issued != size {
			t.Fatalf("fill quota: %d, %v", issued, err)
		}
		remaining -= size
	}

	start := make(chan struct{})
	type result struct {
		batch  []state.ObjectS3Credential
		issued int
		err    error
	}
	results := make(chan result, 2)
	var contenders sync.WaitGroup
	for _, size := range []int{8, api.MaxObjectDownloadPartBatch} {
		batch := newTestDownloadURLBatch(t, bucket, size)
		contenders.Go(func() {
			<-start
			issued, err := batches.IssueObjectDownloadURLBatch(ctx, batch, policy)
			results <- result{batch: batch, issued: issued, err: err}
		})
	}
	close(start)
	contenders.Wait()
	close(results)

	var issued int
	for got := range results {
		issued += got.issued
		if got.err == nil && got.issued != 2 || got.err != nil && (got.issued != 0 || !errors.Is(got.err, state.ErrConflict)) {
			t.Fatalf("competing batch: %d, %v", got.issued, got.err)
		}
		for i, c := range got.batch {
			_, _, err := st.ResolveObjectS3Credential(ctx, c.AccessKeyID)
			if i < got.issued && err != nil || i >= got.issued && !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("part %d disposition disagrees with the issued prefix: %v", i+1, err)
			}
		}
	}
	if issued != 2 {
		t.Fatalf("competing batches issued %d grants for 2 slots", issued)
	}
	usage, err = st.ObjectUsage(ctx, bucket.AccountID, time.Now())
	if err != nil || usage.Authorizations != api.MaxObjectURLCapabilitiesPerBucket+2 {
		t.Fatalf("charged %d authorizations across competing batches: %v", usage.Authorizations, err)
	}
}

func TestObjectDownloadURLBatchPGRollsBackCredentialsAndMeter(t *testing.T) {
	st, pool, _ := pgStoreWithPool(t)
	ctx := t.Context()
	bucket, _ := seedAccounting(t, st)
	_, err := pool.Exec(ctx, `
CREATE FUNCTION reject_s3_batch_charge() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.count - OLD.count > 1 THEN
		RAISE EXCEPTION 'injected final batch charge failure';
	END IF;
	RETURN NEW;
END
$$;
CREATE TRIGGER reject_s3_batch_charge BEFORE UPDATE ON object_storage_authorizations
FOR EACH ROW EXECUTE FUNCTION reject_s3_batch_charge();
`)
	if err != nil {
		t.Fatal(err)
	}
	batch := newTestDownloadURLBatch(t, bucket, 4)
	if issued, err := st.IssueObjectDownloadURLBatch(ctx, batch, accountingPolicy()); err == nil || !strings.Contains(err.Error(), "injected final batch charge failure") || issued != 0 {
		t.Fatalf("injected ledger failure: %d, %v", issued, err)
	}
	var credentials, charges int
	err = pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM object_storage_s3_credentials WHERE bucket_id = $1),
       (SELECT count(*) FROM object_storage_authorizations WHERE account_id = $2)`, bucket.ID, bucket.AccountID).Scan(&credentials, &charges)
	if err != nil || credentials != 0 || charges != 0 {
		t.Fatalf("failed transaction left %d credentials and %d ledger rows: %v", credentials, charges, err)
	}
}

func newTestDownloadURLBatch(t *testing.T, bucket state.ObjectBucket, size int) []state.ObjectS3Credential {
	t.Helper()
	batch := make([]state.ObjectS3Credential, size)
	expiry := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Microsecond)
	for i := range batch {
		c := newTestDownloadURL(t, bucket, true, expiry)
		part := int32(i + 1)
		c.URL.Request.PartNumber = &part
		c.URL.DownloadPart = &state.ObjectURLDownloadPart{
			Offset: int64(i), SizeBytes: 1, ObjectSizeBytes: int64(size), PartsCount: int32(size),
		}
		batch[i] = c
	}
	return batch
}
