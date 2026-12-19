package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type interruptedRepairBatchPlacement struct {
	Placement
	key    string
	cancel context.CancelFunc
}

func (p interruptedRepairBatchPlacement) Current(ctx context.Context, app, bucket, key string) (Version, error) {
	if key == p.key {
		p.cancel()
		return Version{}, ctx.Err()
	}
	return p.Placement.Current(ctx, app, bucket, key)
}

func TestReplicationRepairBatchPreviewAndReplayInterruptedPage(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	worker := Worker{Store: store, Placement: placement}
	keys := []string{"docs/a-eligible", "docs/b-busy", "docs/c-occupied", "docs/d-existing", "docs/e-eligible", "docs/f-next"}
	var busy qualificationObject
	for _, key := range keys {
		source, err := seed.put(ctx, key, "", strings.NewReader(key))
		if err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, worker, policy.ID)
		if key == keys[1] {
			busy = source
		}
		f.mu.Lock()
		delete(f.buckets[policy.TargetBucket], key)
		f.mu.Unlock()
	}
	auditor := AuditRunner{Store: store, Placement: placement}
	auditID, err := auditor.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := RepairBatchRequest{PolicyID: policy.ID, AuditID: auditID, Limit: 5}
	runner := RepairRunner{Store: store, Placement: placement}
	if report, err := runner.PlanBatch(ctx, req, true); err == nil || report.AuditID != "" {
		t.Fatalf("batch applied an unfinished audit: %+v, %v", report, err)
	}
	if done, err := auditor.RunPage(ctx, policy.ID, auditID); err != nil || !done {
		t.Fatalf("audit did not complete: %t, %v", done, err)
	}
	if _, err := seed.put(ctx, busy.Key, busy.ETag, strings.NewReader("ordinary replication still pending")); err != nil {
		t.Fatal(err)
	}
	competing, err := seed.putOn(ctx, policy.TargetBucket, keys[2], "", strings.NewReader("competing destination"))
	if err != nil {
		t.Fatal(err)
	}
	existing, err := runner.Plan(ctx, RepairRequest{PolicyID: policy.ID, AuditID: auditID, Key: keys[3]}, true)
	if err != nil || !immutableID(existing.ID) {
		t.Fatalf("could not seed the existing repair: %+v, %v", existing, err)
	}

	checkPage := func(report RepairBatchResult, dispositions, codes []string) {
		t.Helper()
		if report.PolicyID != policy.ID || report.AuditID != auditID || len(report.Items) != len(dispositions) {
			t.Fatalf("unexpected batch page: %+v", report)
		}
		for i, item := range report.Items {
			if item.Key != keys[i] || item.Disposition != dispositions[i] || item.Code != codes[i] ||
				!immutableID(item.MissingTargetVersion) || item.Code != "" && item.Detail == "" {
				t.Errorf("unexpected outcome at index %d: %+v", i, item)
			}
		}
	}
	assertJobCount := func(want int) {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_repairs WHERE policy_id=$1", policy.ID).Scan(&count); err != nil || count != want {
			t.Fatalf("repair jobs = %d, %v, want %d", count, err, want)
		}
	}
	preview, err := runner.PlanBatch(ctx, req, false)
	if err != nil || preview.Apply || preview.NextCursor == "" {
		t.Fatalf("preview was not a bounded read: %+v, %v", preview, err)
	}
	checkPage(preview, []string{"eligible", "skipped", "skipped", "existing", "eligible"},
		[]string{"", "key_busy", "conflict", "", ""})
	if preview.Items[0].Repair == nil || preview.Items[0].Repair.ID != "" ||
		preview.Items[3].Repair == nil || preview.Items[3].Repair.ID != existing.ID {
		t.Fatalf("preview did not distinguish an eligible key from its existing repair: %+v", preview.Items)
	}
	assertJobCount(1)

	interruptedCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	interrupted := RepairRunner{Store: store, Placement: interruptedRepairBatchPlacement{
		Placement: placement, key: keys[4], cancel: cancel,
	}}
	partial, err := interrupted.PlanBatch(interruptedCtx, req, true)
	if !errors.Is(err, ErrRepairBatchIncomplete) || !errors.Is(err, context.Canceled) ||
		!partial.Apply || partial.NextCursor == "" || partial.NextCursor == preview.NextCursor {
		t.Fatalf("interruption did not preserve the partial page: %+v, %v", partial, err)
	}
	checkPage(partial, []string{"enqueued", "skipped", "skipped", "existing"}, []string{"", "key_busy", "conflict", ""})
	first := partial.Items[0].Repair
	if first == nil || !immutableID(first.ID) {
		t.Fatalf("first repair did not commit before interruption: %+v", partial)
	}
	assertJobCount(2)

	resume := req
	resume.Cursor, resume.Limit = partial.NextCursor, 1
	resumed, err := runner.PlanBatch(ctx, resume, true)
	if err != nil || len(resumed.Items) != 1 || resumed.Items[0].Key != keys[4] ||
		resumed.Items[0].Disposition != "enqueued" || resumed.NextCursor != preview.NextCursor {
		t.Fatalf("batch resumed at the wrong finding: %+v, %v", resumed, err)
	}
	assertJobCount(3)

	replay, err := runner.PlanBatch(ctx, req, true)
	if err != nil || replay.NextCursor != preview.NextCursor {
		t.Fatalf("replaying the page changed the boundary: %+v, %v", replay, err)
	}
	checkPage(replay, []string{"existing", "skipped", "skipped", "existing", "existing"},
		[]string{"", "key_busy", "conflict", "", ""})
	if replay.Items[0].Repair.ID != first.ID || replay.Items[3].Repair.ID != existing.ID ||
		replay.Items[4].Repair.ID != resumed.Items[0].Repair.ID {
		t.Fatalf("replaying the page created new repair identities: %+v", replay.Items)
	}
	assertJobCount(3)

	next := req
	next.Cursor = replay.NextCursor
	for _, bad := range []RepairBatchRequest{
		{PolicyID: uuid.NewString(), AuditID: req.AuditID, Cursor: next.Cursor, Limit: 1},
		{PolicyID: req.PolicyID, AuditID: uuid.NewString(), Cursor: next.Cursor, Limit: 1},
		{PolicyID: req.PolicyID, AuditID: req.AuditID, Cursor: "invalid", Limit: 1},
	} {
		if result, err := runner.PlanBatch(ctx, bad, true); err == nil || result.AuditID != "" {
			t.Errorf("accepted invalid cursor %+v: %+v, %v", bad, result, err)
		}
	}
	last, err := runner.PlanBatch(ctx, next, true)
	if err != nil || len(last.Items) != 1 || last.Items[0].Key != keys[5] ||
		last.Items[0].Disposition != "enqueued" || last.NextCursor != "" {
		t.Fatalf("unexpected final page: %+v, %v", last, err)
	}
	assertJobCount(4)
	if current, err := placement.Current(ctx, policy.App, policy.TargetBucket, keys[2]); err != nil || current != competing.Version {
		t.Fatalf("batch changed the competing destination version: %+v, %v", current, err)
	}
}
