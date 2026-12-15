package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobAdmissionAndFencedCancellation(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1})
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"},
		Command:                []string{"npm", "test"}, Artifact: "test-results"}}

	type response struct {
		job agents.SandboxJob
		err error
	}
	results := make(chan response, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			job, err := s.CreateSandboxJob(ctx, admission, "job-key", req, time.Now().Add(time.Hour))
			results <- response{job, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.job.ID != second.job.ID || first.job.SandboxID != second.job.SandboxID {
		t.Fatalf("concurrent submissions: %+v and %+v", first, second)
	}
	if rows, err := s.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10}); err != nil || len(rows) != 1 {
		t.Fatalf("admitted %d sandbox sessions, err = %v", len(rows), err)
	}
	if _, err := s.SandboxJob(ctx, other, first.job.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("cross-account job read: %v", err)
	}
	conflicting := req
	conflicting.Command = []string{"different"}
	if _, err := s.CreateSandboxJob(ctx, admission, "job-key", conflicting, time.Now().Add(time.Hour)); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("changed submission: %v", err)
	}

	claimed, err := s.ClaimSandboxJob(ctx)
	if err != nil || claimed.ID != first.job.ID || claimed.Lease == "" {
		t.Fatalf("claim %+v, %v", claimed, err)
	}
	if _, err := s.ClaimSandboxJob(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("competing claim: %v", err)
	}
	claimed.State = api.SandboxJobArchiving
	if err := s.SaveSandboxJob(ctx, claimed, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSandboxJobWithoutArchiving(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("ordinary worker claimed an archive write: %v", err)
	}
	claimed, err = s.ClaimSandboxJob(ctx)
	if err != nil || claimed.State != api.SandboxJobArchiving {
		t.Fatalf("archive claim = %+v, %v", claimed, err)
	}
	claimed.State = api.SandboxJobSavingArchive
	lateArchiveID := uuid.NewString()
	claimed.Progress.ArchiveAttemptSnapshotID = lateArchiveID
	if err := s.SaveSandboxJob(ctx, claimed, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_jobs SET lease_until = now() + interval '10 seconds' WHERE id = $1", claimed.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, "different-worker"); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("wrong worker renewed the lease: %v", err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, claimed.Lease); err != nil {
		t.Fatalf("archive renewal: %v", err)
	}
	var extended bool
	if err := pool.QueryRow(ctx, "SELECT lease_until > now() + interval '1 minute' FROM sandbox_jobs WHERE id = $1", claimed.ID).Scan(&extended); err != nil || !extended {
		t.Fatalf("lease extended = %v, %v", extended, err)
	}
	lateReservation := agents.SnapshotReservation{
		AccountID: account, SandboxID: claimed.SandboxID, SnapshotID: lateArchiveID,
		MaxBytes: 256, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour),
	}
	pending, err := s.ReserveSandboxSnapshot(ctx, lateReservation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelSandboxJob(ctx, account, claimed.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, claimed.Lease); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("lease renewal after cancellation: %v", err)
	}
	claimed.State = api.SandboxJobStarting
	if err := s.SaveSandboxJob(ctx, claimed, 0, false); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("dispatch checkpoint after cancellation: %v", err)
	}
	claimed.State = api.SandboxJobClosing
	claimed.Progress.FinishState = api.SandboxJobSucceeded
	if err := s.SaveSandboxJob(ctx, claimed, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("completion after cancellation: %v", err)
	}
	var snapshots []agents.SandboxSnapshot
	for range 2 {
		const size = 256
		archive, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{
			AccountID: account, SandboxID: claimed.SandboxID, SnapshotID: uuid.NewString(),
			MaxBytes: size, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteSandboxSnapshot(ctx, archive.ID, size, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, archive)
	}
	if err := s.ReleaseSandboxJob(ctx, claimed.ID, "stale-worker", snapshots[1].ID); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("discard without current lease: %v", err)
	}
	if err := s.ReleaseSandboxJob(ctx, claimed.ID, claimed.Lease, snapshots[0].ID); err != nil {
		t.Fatal(err)
	}
	for i, archive := range snapshots {
		got, err := s.SandboxSnapshot(ctx, account, archive.ID)
		if err != nil || (got.DeleteRequestedAt != nil) != (i == 0) {
			t.Fatalf("archive %s deletion = %v, %v", archive.ID, got.DeleteRequestedAt, err)
		}
	}
	again, err := s.ClaimSandboxJob(ctx)
	if err != nil || !again.CancelRequested || again.Lease == claimed.Lease ||
		again.State != api.SandboxJobSavingArchive || again.Progress.FinishState != "" {
		t.Fatalf("reclaim %+v, %v", again, err)
	}
	again.State = api.SandboxJobClosing
	again.Progress.FinishState = api.SandboxJobCancelled
	if err := s.SaveSandboxJob(ctx, again, 0, true); err != nil {
		t.Fatal(err)
	}
	// The writer may still be uploading, so the canceled pending row
	// stays until its pending TTL even though completion is fenced.
	assertSweepable := func(wantLate bool) {
		t.Helper()
		due, err := s.SweepableSandboxSnapshots(ctx, time.Hour, 10)
		if err != nil {
			t.Fatal(err)
		}
		wanted := map[string]bool{snapshots[0].ID: true}
		if wantLate {
			wanted[lateArchiveID] = true
		}
		for _, archive := range due {
			if !wanted[archive.ID] {
				t.Fatalf("unrelated or pending archive selected for deletion: %+v", archive)
			}
			delete(wanted, archive.ID)
		}
		if len(wanted) != 0 {
			t.Fatalf("archives missing from sweep: %v", wanted)
		}
	}
	assertSweepable(false)
	digest := strings.Repeat("b", 64)
	if err := s.CompleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey+".previous", 256, digest, nil); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("completed an unmatched reservation: %v", err)
	}
	assertSweepable(false)
	if err := s.CompleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey, 256, digest, nil); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("completed a canceled pending archive: %v", err)
	}
	assertSweepable(true)
	if err := s.DeleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveSandboxSnapshot(ctx, lateReservation); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("reopened a canceled archive after sweeping: %v", err)
	}
	replacement := lateReservation
	replacement.SnapshotID = uuid.NewString()
	replacement.QuotaBytes = 3 * lateReservation.MaxBytes
	next, err := s.ReserveSandboxSnapshot(ctx, replacement)
	if err != nil || next.ReservedBytes != replacement.MaxBytes {
		t.Fatalf("the next archive could not use the released quota: %+v, %v", next, err)
	}
}

func TestSandboxJobWorkspaceRerunBindsReplayToCapturedSource(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	store := agents.New(pool)
	const size = 256
	digest := strings.Repeat("a", 64)
	expires := time.Now().Add(time.Hour)
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: size, QuotaBytes: size, ExpiresAt: expires,
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSnapshot(ctx, source.ID, size, digest); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1, WorkspaceSnapshotID: source.ID})
	req := agents.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"test"}},
		RerunOf:                 uuid.NewString(),
		WorkspaceSource:         &api.SandboxJobWorkspaceSource{SandboxID: uuid.NewString(), Workdir: "/workspace/project"},
	}

	const key = "edited-workspace"
	type result struct {
		job agents.SandboxJob
		err error
	}
	submitted := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			job, err := store.CreateSandboxJob(ctx, admission, key, req, expires)
			submitted <- result{job, err}
		}()
	}
	close(start)
	first, second := <-submitted, <-submitted
	if first.err != nil || second.err != nil || first.job.ID != second.job.ID || first.job.SandboxID != second.job.SandboxID {
		t.Fatalf("concurrent workspace reruns = %+v and %+v", first, second)
	}
	rows, err := store.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].WorkspaceSnapshotID != source.ID {
		t.Fatalf("workspace rerun sessions = %+v, %v", rows, err)
	}
	conflicting := req
	conflicting.SnapshotID = uuid.NewString()
	if _, err := store.CreateSandboxJob(ctx, admission, key, conflicting, expires); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("a different snapshot reused the original key: %v", err)
	}
	conflicting = req
	conflicting.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "project/test/TOKEN"}}
	if _, err := store.CreateSandboxJob(ctx, admission, key, conflicting, expires); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("a different secret choice reused the original key: %v", err)
	}
}

func TestSandboxJobPruneExpiresCheckoutReceipts(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()
	const expired = agents.SandboxCheckoutReceiptPrefix + "expired"
	const live = agents.SandboxCheckoutReceiptPrefix + "live"
	const unrelated = "unrelated expired receipt"
	if _, err := pool.Exec(ctx, `INSERT INTO idempotency_keys (account_id, key, response_status, response_body, created_at)
		VALUES ($1, $2, 200, ''::bytea, now() - interval '25 hours'),
		       ($1, $3, 200, ''::bytea, now() - interval '23 hours'),
		       ($1, $4, 200, ''::bytea, now() - interval '25 hours')`,
		account, expired, live, unrelated); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneSandboxJobs(ctx); err != nil {
		t.Fatal(err)
	}
	var expiredCount, keptCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE key = $2), count(*) FILTER (WHERE key IN ($3, $4))
		FROM idempotency_keys WHERE account_id = $1`, account, expired, live, unrelated).Scan(&expiredCount, &keptCount); err != nil {
		t.Fatal(err)
	}
	if expiredCount != 0 || keptCount != 2 {
		t.Fatalf("after prune: %d expired checkout receipts, %d current or unrelated receipts", expiredCount, keptCount)
	}
}

func TestSandboxJobPruneExpiresWorkspaceCaptureReceipts(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()
	names := []string{
		"sandbox workspace capture\n", "sandbox workspace dispatch\n",
		"sandbox workspace completed\n", "sandbox workspace cancellation\n",
	}
	for _, name := range names {
		if _, err := pool.Exec(ctx, `INSERT INTO idempotency_keys (account_id, key, response_status, response_body, created_at)
			VALUES ($1, $2 || 'old', 204, ''::bytea, now() - interval '25 hours'),
			       ($1, $2 || 'current', 204, ''::bytea, now() - interval '23 hours')`, account, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PruneSandboxJobs(ctx); err != nil {
		t.Fatal(err)
	}
	var expired, live int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE key LIKE '%old'), count(*) FILTER (WHERE key LIKE '%current')
		FROM idempotency_keys WHERE account_id = $1`, account).Scan(&expired, &live); err != nil {
		t.Fatal(err)
	}
	if expired != 0 || live != len(names) {
		t.Fatalf("after prune: %d expired receipts, %d current receipts", expired, live)
	}
}

func TestSandboxJobKeepsSourceLiveThroughStartup(t *testing.T) {
	store := agents.New(open(t))
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	originalExpiry, sandboxExpiry := now.Add(time.Minute), now.Add(time.Hour)
	digest := strings.Repeat("a", 64)
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: 128, QuotaBytes: 128, ExpiresAt: originalExpiry,
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSourceSnapshot(ctx, source.ID, source.StorageKey, 128, digest, 32); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: source.ID, ExpiresAt: sandboxExpiry})
	job, err := store.CreateSandboxJob(ctx, admission, "retain-source", agents.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"test"}},
		SourceSnapshot:          &api.SandboxSnapshot{ID: source.ID, ExpiresAt: originalExpiry},
	}, sandboxExpiry.Add(time.Hour))
	if err != nil || job.Request.SourceSnapshot == nil || !job.Request.SourceSnapshot.ExpiresAt.Equal(sandboxExpiry) {
		t.Fatalf("job receipt = %+v, %v", job.Request.SourceSnapshot, err)
	}
	retained, err := store.SandboxSnapshot(ctx, account, source.ID)
	if err != nil || !retained.ExpiresAt.Equal(sandboxExpiry) {
		t.Fatalf("retained source = %+v, %v", retained, err)
	}
	claim, found, err := store.ClaimSandbox(ctx, "job-source-agentd", uuid.NewString(), ttl, maxLive(10))
	if err != nil || !found || claim.WorkspaceMissing || claim.WorkspaceKey != source.StorageKey {
		t.Fatalf("startup claim = %+v, found=%v, %v", claim, found, err)
	}
}
