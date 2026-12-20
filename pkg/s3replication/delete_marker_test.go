package s3replication

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type markerCopyFixture struct {
	*fixturePlacement
	receipts map[string]api.ObjectDeletion
	markers  int
}

func (f *markerCopyFixture) GetObjectDeletion(_ context.Context, _, bucket, id string) (api.ObjectDeletion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if receipt, ok := f.receipts[id]; ok && receipt.BucketID == bucket {
		return receipt, nil
	}
	return api.ObjectDeletion{}, &api.APIError{Problem: api.Problem{Status: http.StatusNotFound}}
}

func (f *markerCopyFixture) CreateObjectDeletion(_ context.Context, app, bucket string, req api.ObjectDeletionRequest) (api.ObjectDeletion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if receipt, ok := f.receipts[req.ID]; ok {
		return receipt, nil
	}
	if app != f.policy.App || bucket != f.policy.TargetBucket || req.Key != "docs/file" ||
		req.VersionID != "" || req.ExpectedCurrentVersionID != f.dstHead {
		f.t.Error("marker request did not bind the existing destination version", req)
		return api.ObjectDeletion{}, errors.New("incorrect marker precondition")
	}
	marker := Version{ID: uuid.NewString(), Deleted: true}
	f.dst[marker.ID] = fixtureObject{version: marker}
	f.dstHead = marker.ID
	f.markers++
	f.receipts[req.ID] = api.ObjectDeletion{ID: req.ID, BucketID: bucket, Key: req.Key,
		State: "completed", VersionID: marker.ID, DeleteMarker: true}
	return api.ObjectDeletion{}, errors.New("destination committed the marker but acknowledgment was lost")
}

func (f *fixturePlacement) sourceMarker(t *testing.T, visible bool, selector string, lifecycle *string) string {
	t.Helper()
	version := Version{ID: uuid.NewString(), Deleted: true}
	f.mu.Lock()
	f.src[version.ID] = fixtureObject{version: version}
	if visible {
		f.srcHead = version.ID
	}
	f.mu.Unlock()
	receipt := uuid.NewString()
	mustExec(t, f.pool, `
INSERT INTO object_deletions (id,bucket_id,object_key,selector,state,lifecycle_scan_id)
VALUES ($1,$2,'docs/file',$3,'dispatched',$4::uuid)`, receipt, f.policy.SourceBucket, selector, lifecycle)
	mustExec(t, f.pool, "UPDATE object_deletions SET state='completed', delete_marker=true, version_id=$2 WHERE id=$1", receipt, version.ID)
	return version.ID
}

func TestDeleteMarkerReplicationResumesAndKeepsHistory(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := &markerCopyFixture{fixturePlacement: newFixturePlacement(t, pool, policy, account, app),
		receipts: make(map[string]api.ObjectDeletion)}
	f.sourceMarker(t, false, "", nil)
	if status, err := store.Status(ctx, policy.ID); err != nil || status.DeleteMarkersEnabled || status.Pending != 0 {
		t.Fatalf("expected marker replication to be opt-in: %+v, %v", status, err)
	}
	if err := store.EnableDeleteMarkers(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	lifecycle := uuid.NewString()
	f.sourceMarker(t, false, "", &lifecycle)
	f.sourceMarker(t, false, uuid.NewString(), nil)
	if status, err := store.Status(ctx, policy.ID); err != nil || !status.DeleteMarkersEnabled || status.Pending != 0 {
		t.Fatalf("unexpected lifecycle or permanent deletion capture: %+v, %v", status, err)
	}

	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	worker := Worker{Store: store, Placement: placement}
	step := func(w Worker) {
		t.Helper()
		if worked, err := w.RunOnce(ctx, policy.ID); !worked || err != nil {
			t.Fatalf("worker step: %t, %v", worked, err)
		}
	}
	original := f.publish(ctx, t, "original", true)
	step(worker)
	f.mu.Lock()
	oldTarget := f.dstHead
	f.mu.Unlock()

	sourceMarker := f.sourceMarker(t, true, "", nil)
	step(worker)
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Pending != 1 || status.Completed != 1 {
		t.Fatalf("lost acknowledgment should leave durable marker work pending: %+v, %v", status, err)
	}
	mustExec(t, pool, "UPDATE object_replication_work SET available_at=now() WHERE policy_id=$1 AND state='pending'", policy.ID)
	step(Worker{Store: Store{Pool: pool}, Placement: placement})
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Completed != 2 || status.Pending != 0 {
		t.Fatalf("marker replay did not settle: %+v, %v", status, err)
	}
	f.mu.Lock()
	head, marks, old := f.dst[f.dstHead], f.markers, f.dst[oldTarget]
	f.mu.Unlock()
	if !head.version.Deleted || marks != 1 || !bytes.Equal(old.data, original.data) {
		t.Fatalf("marker replication did not keep the prior destination version: marker=%t writes=%d", head.version.Deleted, marks)
	}
	var verifiedSourceMarker string
	if err := pool.QueryRow(ctx, `
SELECT source_version_id::text FROM object_replication_heads WHERE policy_id=$1 AND target_etag IS NULL`, policy.ID).
		Scan(&verifiedSourceMarker); err != nil || verifiedSourceMarker != sourceMarker {
		t.Fatalf("did not persist an exact marker head: %s, %v", verifiedSourceMarker, err)
	}

	// The marker remains in history while a new live version restores the key.
	newer := f.publish(ctx, t, "replacement", true)
	step(worker)
	// A delayed earlier marker receipt cannot hide it.
	f.sourceMarker(t, false, "", nil)
	step(worker)
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Completed != 3 || status.Superseded != 1 || status.Pending != 0 {
		t.Fatalf("unexpected status after recreation and late delete: %+v, %v", status, err)
	}
	metrics := scrapeReplication(t, NewMetricsHandler(store), policy)
	if metrics.value(t, "recovery_attempts_total", "operation", "delete_marker") != 1 ||
		metrics.metric(t, "verification_seconds", "operation", "delete_marker").GetHistogram().GetSampleCount() != 1 {
		t.Fatal("marker recovery did not emit one recovery attempt and one verification")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markers != 1 || f.puts != 2 || !bytes.Equal(f.dst[f.dstHead].data, newer.data) {
		t.Fatal("delayed marker hid the newer replica or issued an extra mutation")
	}
}

func TestDeleteMarkerResumeDiscardsUnsubmittedSupersededMarker(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableDeleteMarkers(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	f := &markerCopyFixture{fixturePlacement: newFixturePlacement(t, pool, policy, account, app),
		receipts: make(map[string]api.ObjectDeletion)}
	worker := Worker{Store: store, Placement: APIPlacement{Client: f, ScratchDir: t.TempDir()}}
	f.publish(ctx, t, "original", true)
	runRepairTestWorker(t, worker, policy.ID)
	f.sourceMarker(t, true, "", nil)
	work, err := store.Claim(ctx, policy.ID)
	if err != nil || work == nil || !work.DeleteMarker {
		t.Fatalf("claim delete marker: %+v, %v", work, err)
	}
	if err := store.SaveDeleteAttempt(ctx, *work, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, *work, retry("interrupted_before_submit")); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, "UPDATE object_replication_work SET available_at=now() WHERE id=$1", work.Sequence)
	newer := f.publish(ctx, t, "replacement", true)
	runRepairTestWorker(t, worker, policy.ID)
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Superseded != 1 || status.Pending != 1 {
		t.Fatalf("superseded marker did not release the replacement: %+v, %v", status, err)
	}
	runRepairTestWorker(t, worker, policy.ID)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markers != 0 || !bytes.Equal(f.dst[f.dstHead].data, newer.data) {
		t.Fatal("resuming an unsubmitted marker hid the destination or blocked the replacement")
	}
}

func TestDeleteMarkerFinishReconcilesLateAdmission(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableDeleteMarkers(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	f := newFixturePlacement(t, pool, policy, account, app)
	f.sourceMarker(t, true, "", nil)
	work, err := store.Claim(ctx, policy.ID)
	if err != nil || work == nil || !work.DeleteMarker {
		t.Fatalf("claim delete marker: %+v, %v", work, err)
	}
	work.DeleteReceiptID = uuid.NewString()
	if err := store.SaveDeleteAttempt(ctx, *work, work.DeleteReceiptID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `
INSERT INTO object_deletions (id,bucket_id,object_key,selector,state)
VALUES ($1,$2,$3,'','prepared')`, work.DeleteReceiptID, work.TargetBucket, work.Key)
	if err := store.Finish(ctx, *work, Outcome{State: "superseded", RequireUnadmittedDelete: true}); err != nil {
		t.Fatal(err)
	}
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Superseded != 0 || status.Pending != 1 {
		t.Fatalf("late journal admission escaped reconciliation: %+v, %v", status, err)
	}
}
