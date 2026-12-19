package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestScheduledRepairPreviewPacesAndResumesWithoutQueueing(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seeder := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	keys := []string{"docs/a", "docs/b", "docs/c"}
	for _, key := range keys {
		if _, err := seeder.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
		f.mu.Lock()
		f.buckets[policy.TargetBucket][key][0].data[0] ^= 1
		f.mu.Unlock()
	}

	runner := RepairRunner{Store: store, Placement: placement}
	expectNoBatch := func() {
		t.Helper()
		if result, err := runner.RunScheduledPreview(ctx, policy.ID); result != nil || err != nil {
			t.Fatalf("unexpected preview batch: %+v, %v", result, err)
		}
	}
	makeDue := func() {
		t.Helper()
		mustExec(t, pool, "UPDATE object_replication_repair_preview_schedules SET next_batch_at=now() WHERE policy_id=$1", policy.ID)
	}
	configure := func(enabled bool, bytes int64) {
		t.Helper()
		if err := store.ConfigureRepairPreviewSchedule(ctx, policy.ID, RepairPreviewScheduleConfig{
			Enabled: enabled, Limit: 2, MaxBytes: bytes,
		}); err != nil {
			t.Fatal(err)
		}
	}
	expectNoBatch()
	configure(true, 1)
	scrubber := ScrubRunner{Store: store, Placement: placement}
	id, err := scrubber.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectNoBatch()
	if _, err := scrubber.RunBatch(ctx, policy.ID, id, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	waiting, err := runner.RunScheduledPreview(ctx, policy.ID)
	if err != nil || waiting == nil || waiting.State != "budget_wait" || waiting.ScrubID != id ||
		waiting.NextReadBytes != int64(len(keys[0]))+1 || waiting.ReservedReadBytes != 0 {
		t.Fatalf("expected a budget wait before any source read: %+v, %v", waiting, err)
	}
	makeDue()
	expectNoBatch()
	configure(true, DefaultScrubReadBudget)

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	interrupted := RepairRunner{Store: store, Placement: &recordingCorruptionBatchPlacement{
		Placement: placement, cancelOn: keys[1], cancel: cancel,
	}}
	partial, err := interrupted.RunScheduledPreview(cancelCtx, policy.ID)
	if !errors.Is(err, ErrRepairBatchIncomplete) || !errors.Is(err, context.Canceled) || partial == nil ||
		partial.State != "pending" || partial.Outcomes.Eligible != 1 || !partial.LastBatchFailed {
		t.Fatalf("interrupted batch did not checkpoint completed results: %+v, %v", partial, err)
	}
	expectNoBatch()
	makeDue()
	mustExec(t, pool, `UPDATE object_replication_repair_preview_schedules SET lease_token=$2,lease_until=now()+interval '1 minute'
WHERE policy_id=$1`, policy.ID, uuid.NewString())
	expectNoBatch()
	mustExec(t, pool, "UPDATE object_replication_repair_preview_schedules SET lease_until=now() WHERE policy_id=$1", policy.ID)

	f.mu.Lock()
	damaged := f.buckets[policy.TargetBucket][keys[1]][0].version
	f.buckets[policy.TargetBucket][keys[1]] = append(f.buckets[policy.TargetBucket][keys[1]], fixtureObject{
		version: Version{ID: uuid.NewString(), ETag: damaged.ETag}, data: []byte("competing version"),
	})
	f.mu.Unlock()
	resumed, err := runner.RunScheduledPreview(ctx, policy.ID)
	if err != nil || resumed == nil || resumed.State != "completed" || resumed.ScrubID != id ||
		resumed.Outcomes.Eligible != 2 || resumed.Outcomes.Skipped["conflict"] != 1 || resumed.LastBatchFailed {
		t.Fatalf("resume lost or double-counted outcomes: %+v, %v", resumed, err)
	}
	makeDue()
	expectNoBatch()
	configure(false, 1)
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.RepairPreview == nil || status.RepairPreview.State != "paused" ||
		status.RepairPreview.BatchBytes != DefaultScrubReadBudget || status.RepairPreview.Outcomes.Eligible != 2 {
		t.Fatalf("disabling the schedule lost the preview or its budget: %+v, %v", status.RepairPreview, err)
	}

	f.mu.Lock()
	for _, key := range keys {
		original := f.buckets[policy.TargetBucket][key][0]
		original.data = []byte(key)
		f.buckets[policy.TargetBucket][key] = []fixtureObject{original}
	}
	f.mu.Unlock()
	cleanID, err := scrubber.Start(ctx, policy.ID)
	if err != nil || cleanID == id {
		t.Fatalf("could not start a new scrub: %s, %v", cleanID, err)
	}
	if _, err := scrubber.RunBatch(ctx, policy.ID, cleanID, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	expectNoBatch()
	configure(true, DefaultScrubReadBudget)
	clean, err := runner.RunScheduledPreview(ctx, policy.ID)
	if err != nil || clean == nil || clean.State != "completed" || clean.ScrubID != cleanID ||
		clean.Outcomes.Eligible != 0 || len(clean.Outcomes.Skipped) != 0 || clean.ReservedReadBytes != 0 {
		t.Fatalf("new clean scrub did not replace the earlier preview: %+v, %v", clean, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_repairs WHERE policy_id=$1", policy.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("scheduled preview queued %d repairs, %v", count, err)
	}
}
