package s3replication

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

type recordingCorruptionBatchPlacement struct {
	Placement
	keys     []string
	cancelOn string
	cancel   context.CancelFunc
}

func (p *recordingCorruptionBatchPlacement) Stage(ctx context.Context, w Work) (StagedPayload, error) {
	p.keys = append(p.keys, w.Key)
	if w.Key == p.cancelOn {
		p.cancel()
		return StagedPayload{}, ctx.Err()
	}
	return p.Placement.Stage(ctx, w)
}

func TestCorruptionRepairBatchBudgetAndReplay(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	keys := []string{"docs/a-repair", "docs/b-unverified", "docs/c-repair", "docs/d-competing", "docs/e-repair"}
	for _, key := range keys {
		if _, err := seed.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
		f.mu.Lock()
		target := &f.buckets[policy.TargetBucket][key][0]
		target.data[0] ^= 1
		f.mu.Unlock()
	}

	scrubber := ScrubRunner{Store: store, Placement: placement}
	id, err := scrubber.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := CorruptionRepairBatchRequest{PolicyID: policy.ID, ScrubID: id, Limit: 4, MaxBytes: DefaultScrubReadBudget}
	recording := &recordingCorruptionBatchPlacement{Placement: placement}
	runner := RepairRunner{Store: store, Placement: recording}
	if report, err := runner.PlanCorruptionBatch(ctx, req, true); err == nil || report.ScrubID != "" {
		t.Fatalf("accepted unfinished scrub: %+v, %v", report, err)
	}
	if _, err := scrubber.RunBatch(ctx, policy.ID, id, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_scrub_findings SET code='unverified' WHERE scrub_id=$1 AND object_key=$2", id, keys[1])
	f.mu.Lock()
	competingKey := keys[3]
	damaged := f.buckets[policy.TargetBucket][competingKey][0].version
	f.buckets[policy.TargetBucket][competingKey] = append(f.buckets[policy.TargetBucket][competingKey], fixtureObject{
		version: Version{ID: uuid.NewString(), ETag: damaged.ETag}, data: []byte("competing version"),
	})
	f.mu.Unlock()

	firstRead := int64(len(keys[0])) + 1
	nextRead := int64(len(keys[2])) + 1
	bounded := req
	bounded.MaxBytes = firstRead - 1
	zero, err := runner.PlanCorruptionBatch(ctx, bounded, false)
	if err != nil || len(zero.Items) != 0 || zero.NextReadBytes != firstRead ||
		zero.NextCursor == "" || zero.ReservedReadBytes != 0 || len(recording.keys) != 0 {
		t.Fatalf("failed to stop before the first unbudgeted read: %+v, %v", zero, err)
	}
	bounded.Cursor, bounded.MaxBytes = zero.NextCursor, firstRead
	preview, err := runner.PlanCorruptionBatch(ctx, bounded, false)
	if err != nil || preview.Apply || len(preview.Items) != 1 || preview.Items[0].Key != keys[0] ||
		preview.Items[0].Disposition != "eligible" || preview.NextReadBytes != nextRead ||
		preview.ReservedReadBytes != firstRead || !slices.Equal(recording.keys, keys[:1]) {
		t.Fatalf("preview crossed the byte boundary or read an unverified finding: %+v, %v", preview, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_repairs WHERE policy_id=$1", policy.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("preview queued %d jobs, %v", count, err)
	}
	windowed, err := runner.planCorruptionBatch(ctx, req, false, "", time.Now().Add(-time.Second))
	if err != nil || len(windowed.Items) != 1 || windowed.NextCursor != preview.NextCursor {
		t.Fatalf("scheduled page did not checkpoint its first item at the time boundary: %+v, %v", windowed, err)
	}
	recording.keys = recording.keys[:1]
	bounded.Cursor, bounded.MaxBytes = preview.NextCursor, nextRead
	resumedPreview, err := runner.PlanCorruptionBatch(ctx, bounded, false)
	if err != nil || len(resumedPreview.Items) != 1 || resumedPreview.Items[0].Key != keys[2] ||
		resumedPreview.ReservedReadBytes != nextRead || !slices.Equal(recording.keys, []string{keys[0], keys[2]}) {
		t.Fatalf("resumed preview did not start at the first unresolved mismatch: %+v, %v", resumedPreview, err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	recording.cancelOn, recording.cancel = keys[2], cancel
	partial, err := runner.PlanCorruptionBatch(cancelCtx, req, true)
	if !errors.Is(err, ErrRepairBatchIncomplete) || !errors.Is(err, context.Canceled) || len(partial.Items) != 1 ||
		partial.Items[0].Disposition != "enqueued" || partial.NextCursor != preview.NextCursor ||
		partial.ReservedReadBytes != firstRead+nextRead {
		t.Fatalf("interruption lost a committed result or advanced its cursor: %+v, %v", partial, err)
	}
	first := partial.Items[0].Repair
	if first == nil || !immutableID(first.ID) {
		t.Fatalf("first repair did not commit: %+v", partial)
	}

	recording.cancelOn = ""
	req.Cursor = partial.NextCursor
	resumed, err := runner.PlanCorruptionBatch(ctx, req, true)
	if err != nil || len(resumed.Items) != 3 || resumed.Items[0].Key != keys[2] ||
		resumed.Items[0].Disposition != "enqueued" || resumed.Items[1].Key != keys[3] ||
		resumed.Items[1].Code != "conflict" || resumed.Items[2].Key != keys[4] ||
		resumed.Items[2].Disposition != "enqueued" || resumed.NextCursor != "" {
		t.Fatalf("resume did not honor filtering or the competing destination: %+v, %v", resumed, err)
	}
	req.Cursor, req.MaxBytes = "", 1
	replayed, err := runner.PlanCorruptionBatch(ctx, req, true)
	if err != nil || len(replayed.Items) != 2 || replayed.Items[0].Disposition != "existing" ||
		replayed.Items[0].Repair == nil || replayed.Items[0].Repair.ID != first.ID ||
		replayed.Items[1].Repair == nil || replayed.Items[1].Repair.ID != resumed.Items[0].Repair.ID ||
		replayed.ReservedReadBytes != 0 || replayed.NextReadBytes == 0 {
		t.Fatalf("replay did not reuse the original IDs without reading them: %+v, %v", replayed, err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_repairs WHERE policy_id=$1", policy.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("repair replay left %d jobs, %v", count, err)
	}
	for _, bad := range []CorruptionRepairBatchRequest{
		{PolicyID: uuid.NewString(), ScrubID: id, Limit: 1, MaxBytes: 1, Cursor: partial.NextCursor},
		{PolicyID: policy.ID, ScrubID: uuid.NewString(), Limit: 1, MaxBytes: 1, Cursor: partial.NextCursor},
		{PolicyID: policy.ID, ScrubID: id, Limit: 1, MaxBytes: 1, Cursor: RepairBatchRequest{PolicyID: policy.ID, AuditID: id}.cursorAfter(keys[0])},
	} {
		if _, err := runner.PlanCorruptionBatch(ctx, bad, true); err == nil {
			t.Errorf("accepted cursor outside this scrub: %+v", bad)
		}
	}
}

func TestScheduledCorruptionRepairLeaseRenewsUntilOwnershipLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		finished := make(chan error, 1)
		renewed := 0
		go func() {
			finished <- renewScheduledCorruptionRepairLease(ctx, func(context.Context) (int64, error) {
				renewed++
				if renewed > 1 {
					return 0, nil
				}
				return 1, nil
			})
		}()
		synctest.Wait()
		time.Sleep(multipartLeaseDuration / 2)
		synctest.Wait()
		if renewed != 1 {
			t.Fatalf("expected a renewal before the initial lease expired, got %d", renewed)
		}
		if err := <-finished; !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("heartbeat must stop when ownership is lost: %v", err)
		}
	})
}
