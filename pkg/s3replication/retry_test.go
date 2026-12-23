package s3replication

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type throttledPlacement struct {
	Placement
	key string
}

func (p throttledPlacement) Stage(ctx context.Context, work Work) (StagedPayload, error) {
	if work.Key == p.key {
		return StagedPayload{}, &api.APIError{Problem: api.Problem{Status: http.StatusTooManyRequests}}
	}
	return p.Placement.Stage(ctx, work)
}

func TestReplicationRetrySurvivesWorkerRestartAndDrainsOtherKeys(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	key, independent := "docs/throttled", "docs/independent"
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	f.mu.Lock()
	f.delayTargetReceiptFor = key
	f.mu.Unlock()
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	if _, err := seed.put(ctx, key, "", strings.NewReader("copy whose acknowledgment is lost")); err != nil {
		t.Fatal(err)
	}

	run := func(p Placement, wantWork bool) time.Time {
		t.Helper()
		worker := Worker{Store: Store{Pool: pool}, Placement: p}
		started := time.Now()
		if worked, err := worker.RunOnce(ctx, policy.ID); err != nil || worked != wantWork {
			t.Fatalf("RunOnce = %v, %v, want worked=%v", worked, err, wantWork)
		}
		return started
	}
	readFailure := func(code, disposition string) Failure {
		t.Helper()
		s, err := store.Status(ctx, policy.ID)
		if err != nil || len(s.Failures) != 1 {
			t.Fatalf("expected one retry for %s: %+v, %v", key, s, err)
		}
		failure := s.Failures[0]
		if failure.Key != key || failure.Code != code || failure.Disposition != disposition ||
			failure.NextRetryAt == nil || failure.ConfirmedFailures != 0 {
			t.Fatalf("unexpected scheduled failure: %+v", failure)
		}
		return failure
	}
	assertDelay := func(next, started time.Time, earliest, latest time.Duration) {
		t.Helper()
		if next.Before(started.Add(earliest)) || next.After(time.Now().Add(latest)) {
			t.Fatalf("retry at %s outside the %s–%s window for work started at %s", next, earliest, latest, started)
		}
	}
	due := func() {
		t.Helper()
		mustExec(t, pool, "UPDATE object_replication_work SET available_at=now() WHERE policy_id=$1 AND object_key=$2", policy.ID, key)
	}
	throttled := throttledPlacement{placement, key}
	started := run(throttled, true)
	first := readFailure("source_read_failed", "backing_off")
	assertDelay(*first.NextRetryAt, started, 7500*time.Millisecond, 15*time.Second)
	run(placement, false)
	due()
	started = run(throttled, true)
	second := readFailure("source_read_failed", "backing_off")
	assertDelay(*second.NextRetryAt, started, 15*time.Second, 30*time.Second)

	if _, err := seed.put(ctx, independent, "", strings.NewReader("unrelated copy")); err != nil {
		t.Fatal(err)
	}
	run(placement, true)
	unchanged := readFailure("source_read_failed", "backing_off")
	if !second.NextRetryAt.Equal(*unchanged.NextRetryAt) || second.Attempts != unchanged.Attempts {
		t.Fatalf("another key changed the retry schedule: before %+v, after %+v", second, unchanged)
	}

	due()
	started = run(placement, true)
	waiting := readFailure("awaiting_write_receipt", "awaiting_receipt")
	assertDelay(*waiting.NextRetryAt, started, 2500*time.Millisecond, 5*time.Second)
	var uploadID string
	if err := pool.QueryRow(ctx, "SELECT upload_id::text FROM object_replication_work WHERE id=$1", waiting.ID).Scan(&uploadID); err != nil {
		t.Fatal(err)
	}
	for range maxConfirmedWriteFailures + 1 {
		due()
		run(placement, true)
		waiting = readFailure("awaiting_write_receipt", "awaiting_receipt")
	}
	f.mu.Lock()
	history := f.buckets[policy.TargetBucket][key]
	other := len(f.buckets[policy.TargetBucket][independent])
	f.mu.Unlock()
	if len(history) != 1 || other != 1 || waiting.Attempts <= maxConfirmedWriteFailures {
		t.Fatalf("target versions for waiting key=%d, independent key=%d, attempts=%d", len(history), other, waiting.Attempts)
	}
	version := history[0].version
	mustExec(t, pool, "UPDATE object_upload_completions SET status='completed',write_phase='settled',version_id=$2,etag=$3 WHERE id=$1",
		uploadID, version.ID, version.ETag)
	due()
	run(placement, true)
	s, err := store.Status(ctx, policy.ID)
	if err != nil || s.Completed != 2 || s.Pending != 0 || s.Blocked != 0 {
		t.Fatalf("failed to recover the original target version: %+v, %v", s, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := f.buckets[policy.TargetBucket][key]; len(got) != 1 || got[0].version.ID != version.ID {
		t.Fatalf("reconciliation published another destination version: %+v", got)
	}
}

func TestReplicationConfirmedFailureBudgetAndOperatorReset(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	f.mu.Lock()
	f.rejectTargetWrites = true
	f.mu.Unlock()
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	if _, err := seed.put(ctx, "docs/rejected", "", strings.NewReader("rejected copy")); err != nil {
		t.Fatal(err)
	}
	// Old workers and receipt polls can leave many claims on a live row.
	mustExec(t, pool, "UPDATE object_replication_work SET attempts=20 WHERE policy_id=$1", policy.ID)
	worker := Worker{Store: store, Placement: placement}
	var failure Failure
	for count := int32(1); count <= maxConfirmedWriteFailures; count++ {
		mustExec(t, pool, "UPDATE object_replication_work SET available_at=now() WHERE policy_id=$1", policy.ID)
		if worked, err := worker.RunOnce(ctx, policy.ID); err != nil || !worked {
			t.Fatalf("failed to process confirmed failure %d: %t, %v", count, worked, err)
		}
		status, err := store.Status(ctx, policy.ID)
		if err != nil || len(status.Failures) != 1 {
			t.Fatalf("failed to read confirmed failure %d: %+v, %v", count, status, err)
		}
		failure = status.Failures[0]
		if failure.ConfirmedFailures != count || failure.Code != "destination_write_failed" {
			t.Fatalf("wrong budget after failure %d: %+v", count, failure)
		}
		if count < maxConfirmedWriteFailures && (failure.Disposition != "backing_off" || failure.NextRetryAt == nil) {
			t.Fatalf("blocked before the confirmed write budget ran out: %+v", failure)
		}
	}
	if failure.Disposition != "blocked" || failure.NextRetryAt != nil {
		t.Fatalf("exhausted budget remained eligible to retry: %+v", failure)
	}
	if err := store.Retry(ctx, policy.ID, failure.ID); err != nil {
		t.Fatal(err)
	}
	if worked, err := worker.RunOnce(ctx, policy.ID); err != nil || !worked {
		t.Fatalf("operator retry was not eligible: %t, %v", worked, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || len(status.Failures) != 1 || status.Failures[0].ConfirmedFailures != 1 ||
		status.Failures[0].Attempts != 1 || status.Failures[0].NextRetryAt == nil {
		t.Fatalf("operator retry failed to reset the budget: %+v, %v", status, err)
	}
}

func TestReplicationRetryDelayCeilings(t *testing.T) {
	for _, tc := range []struct {
		code    string
		ceiling time.Duration
	}{
		{"source_read_failed", 5 * time.Minute},
		{"awaiting_write_receipt", 30 * time.Second},
		{"awaiting_delete_receipt", 30 * time.Second},
		{"awaiting_multipart_completion", 30 * time.Second},
	} {
		t.Run(tc.code, func(t *testing.T) {
			outcome := retry(tc.code)
			scheduleRetry(Work{RetryCode: tc.code, RetryStreak: maxRetryStreak}, &outcome)
			if outcome.RetryStreak != maxRetryStreak || outcome.RetryAfter < tc.ceiling/2 || outcome.RetryAfter > tc.ceiling {
				t.Fatalf("retry exceeded its scheduling bounds: %+v", outcome)
			}
		})
	}
}
