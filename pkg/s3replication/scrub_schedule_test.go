package s3replication

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestScheduledScrubPacesBatchesAndResumesWithinBudget(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	copier := Worker{Store: store, Placement: placement}
	const small = "replica bytes"
	const large = "a larger replica payload that needs a higher per-batch budget"
	const badKey = "docs/002"
	for _, object := range []struct{ key, payload string }{
		{"docs/001", small}, {badKey, small}, {"docs/003", large},
	} {
		if _, err := seed.put(ctx, object.key, "", strings.NewReader(object.payload)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, copier, policy.ID)
	}
	f.mu.Lock()
	replica := &f.buckets[policy.TargetBucket][badKey][0]
	corruptedVersion := replica.version.ID
	replica.data = append([]byte(nil), replica.data...)
	replica.data[0] ^= 1
	f.mu.Unlock()

	runner := ScrubRunner{Store: store, Placement: placement}
	run := func(r ScrubRunner, wantBytes, wantNext int64) {
		t.Helper()
		batch, err := r.RunScheduled(ctx, policy.ID)
		if err != nil || batch.BatchBytesRead != wantBytes || batch.NextReadBytes != wantNext {
			t.Fatalf("scheduled batch = %+v, want %d bytes and next request %d, err=%v", batch, wantBytes, wantNext, err)
		}
	}
	scrape := func() replicationScrape {
		t.Helper()
		return scrapeReplication(t, NewMetricsHandler(Store{Pool: pool}), policy)
	}
	advanceBatch := func() {
		t.Helper()
		mustExec(t, pool, "UPDATE object_replication_scrub_schedules SET next_batch_at=now()-interval '1 second' WHERE policy_id=$1", policy.ID)
	}
	const smallBudget = int64(len(small)) + 1
	const largeBudget = int64(len(large)) + 1

	run(runner, 0, 0)
	if err := store.ConfigureScrubSchedule(ctx, policy.ID, 24*time.Hour, smallBudget); err != nil {
		t.Fatal(err)
	}
	run(runner, int64(len(small)), smallBudget)
	first, err := store.ScrubReport(ctx, policy.ID, "", "")
	if err != nil || first.CompletedAt != nil || first.Verified != 1 || first.BytesRead != int64(len(small)) {
		t.Fatalf("first scheduled batch did not persist exactly one object: %+v, %v", first, err)
	}
	// Two ticks inside the same pacing window must not start another batch.
	run(runner, 0, 0)
	progress := scrape()
	if progress.value(t, "scrub_active_objects_reviewed") != 1 ||
		progress.value(t, "scrub_active_bytes_read") != float64(len(small)) ||
		progress.value(t, "scrub_next_read_bytes") != 0 {
		t.Fatal("active progress is missing, or an ordinary batch boundary was reported as a budget block")
	}

	// Simulate a worker that died while owning the run between batches.
	advanceBatch()
	mustExec(t, pool, `UPDATE object_replication_scrubs
SET lease_token=$2,lease_until=now()+interval '1 minute' WHERE id=$1`, first.ID, uuid.NewString())
	replacement := ScrubRunner{Store: Store{Pool: pool}, Placement: placement}
	run(replacement, 0, 0)
	mustExec(t, pool, "UPDATE object_replication_scrubs SET lease_until=now()-interval '1 second' WHERE id=$1", first.ID)
	run(replacement, int64(len(small)), largeBudget)
	waiting, err := store.ScrubReport(ctx, policy.ID, "", "")
	if err != nil || waiting.ID != first.ID || waiting.CompletedAt != nil || waiting.ObjectsReviewed != 2 ||
		waiting.Verified != 1 || waiting.Mismatches != 1 || waiting.BytesRead != 2*int64(len(small)) ||
		len(waiting.Findings) != 1 || waiting.Findings[0] != (ScrubFinding{
		Key: badKey, TargetVersionID: corruptedVersion, Code: "checksum_mismatch",
	}) {
		t.Fatalf("replacement did not resume at the damaged replica and stop before the oversized read: %+v, %v", waiting, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.ScrubSchedule == nil || status.ScrubSchedule.BatchBytes != smallBudget ||
		status.ScrubSchedule.NextReadBytes != largeBudget || status.ScrubSchedule.FreshnessDeadline.IsZero() {
		t.Fatalf("policy status is missing the required budget or deadline: %+v, %v", status, err)
	}
	damage := scrape()
	if damage.value(t, "scrub_next_read_bytes") != float64(largeBudget) ||
		damage.value(t, "scrub_confirmed_mismatches") != 1 ||
		damage.value(t, "scrub_active_bytes_read") != 2*float64(len(small)) ||
		damage.value(t, "scrub_last_completed_timestamp_seconds") != 0 {
		t.Fatal("confirmed damage and blocked budget must be visible before the run completes")
	}

	advanceBatch()
	run(replacement, 0, largeBudget)
	if err := store.ConfigureScrubSchedule(ctx, policy.ID, 24*time.Hour, largeBudget); err != nil {
		t.Fatal(err)
	}
	advanceBatch()
	run(replacement, int64(len(large)), 0)
	complete, err := store.ScrubReport(ctx, policy.ID, "", "")
	if err != nil || complete.ID != first.ID || complete.CompletedAt == nil || complete.Mismatches != 1 ||
		complete.ObjectsReviewed != 3 || complete.BytesRead != 2*int64(len(small))+int64(len(large)) {
		t.Fatalf("larger budget did not finish the same scrub: %+v, %v", complete, err)
	}
	advanceBatch()
	run(replacement, 0, 0)
	if completed := scrape(); completed.value(t, "scrub_next_read_bytes") != 0 ||
		completed.value(t, "scrub_confirmed_mismatches") != 1 || completed.value(t, "scrub_active") != 0 {
		t.Fatal("completion should retain the mismatch and clear active-run signals")
	}

	// Restore the fixture payload, then advance the schedule to its next cycle.
	f.mu.Lock()
	f.buckets[policy.TargetBucket][badKey][0].data = []byte(small)
	f.mu.Unlock()
	mustExec(t, pool, "UPDATE object_replication_scrub_schedules SET configured_at=now()-interval '2 days' WHERE policy_id=$1", policy.ID)
	mustExec(t, pool, `UPDATE object_replication_scrubs SET started_at=now()-interval '26 hours',completed_at=now()-interval '25 hours'
WHERE id=$1`, complete.ID)
	advanceBatch()
	if deadline := scrape().value(t, "scrub_freshness_deadline_timestamp_seconds"); deadline >= float64(time.Now().Unix()) {
		t.Fatalf("elapsed scrub freshness deadline should be stale: %v", deadline)
	}
	run(replacement, 2*int64(len(small)), largeBudget)
	if got := scrape().value(t, "scrub_confirmed_mismatches"); got != 1 {
		t.Fatalf("unfinished recheck cleared previous damage: %v", got)
	}
	advanceBatch()
	run(replacement, int64(len(large)), 0)
	clean := scrape()
	if clean.value(t, "scrub_confirmed_mismatches") != 0 || clean.value(t, "scrub_objects", "outcome", "verified") != 3 ||
		clean.value(t, "scrub_freshness_deadline_timestamp_seconds") <= float64(time.Now().Unix()) {
		t.Fatal("completed clean scrub must clear the mismatch and refresh the deadline")
	}
}

func TestScheduledScrubHonorsPolicyStateAndRecentManualCompletion(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	runner := ScrubRunner{Store: store, Placement: APIPlacement{Client: f}}
	id, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunBatch(ctx, policy.ID, id, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureScrubSchedule(ctx, policy.ID, time.Hour, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}

	checkIdle := func() {
		t.Helper()
		if batch, err := runner.RunScheduled(ctx, policy.ID); err != nil || batch != (ScrubBatch{}) {
			t.Fatalf("expected an idle tick: %+v, %v", batch, err)
		}
		latest, err := store.ScrubReport(ctx, policy.ID, "", "")
		if err != nil || latest.ID != id || latest.CompletedAt == nil {
			t.Fatalf("scheduler started a scrub unexpectedly: %+v, %v", latest, err)
		}
	}
	checkIdle()
	mustExec(t, pool, "UPDATE object_replication_scrubs SET completed_at=now()-interval '2 hours' WHERE id=$1", id)
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	checkIdle()
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureScrubSchedule(ctx, policy.ID, 0, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	checkIdle()
}
