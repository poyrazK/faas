package s3replication

import (
	"bytes"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

func TestMultipartReplicationRepairResumesPartAndCompletionAcknowledgments(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newFixturePlacement(t, pool, policy, account, app)
	m := newMultipartFixture(t, f)
	m.dropAcks = false
	placement := APIPlacement{Client: m, ScratchDir: t.TempDir()}
	payload := bytes.Repeat([]byte{0x9a}, 65<<20)
	source := f.publishBytes(ctx, t, "large-repair", true, payload)
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)

	m.mu.Lock()
	original := m.session
	delete(f.dst, original.VersionID)
	f.dstHead = ""
	m.session = api.ObjectMultipartUpload{}
	m.parts, m.partPuts = make(map[int32][]byte), make(map[int32]int)
	m.dropAcks = true
	m.mu.Unlock()
	if original.State != "completed" || original.VersionID == "" {
		t.Fatalf("fixture did not copy the original multipart version: %+v", original)
	}

	request := RepairRequest{PolicyID: policy.ID, AuditID: completedMissingAudit(t, store, placement, policy.ID), Key: "docs/file"}
	repair := RepairRunner{Store: store, Placement: placement}
	preview, err := repair.Plan(ctx, request, false)
	if err != nil || preview.State != "eligible" || preview.Size != int64(len(payload)) {
		t.Fatalf("65 MiB repair preview failed: %+v, %v", preview, err)
	}
	job, err := repair.Plan(ctx, request, true)
	if err != nil || job.State != "pending" || job.NextRetryAt == nil || job.NextRetryAt.IsZero() {
		t.Fatalf("multipart repair was not scheduled: %+v, %v", job, err)
	}
	var visibleToOlderWorker bool
	if err := pool.QueryRow(ctx, "SELECT available_at<=now() FROM object_replication_repairs WHERE id=$1", job.ID).
		Scan(&visibleToOlderWorker); err != nil || visibleToOlderWorker {
		t.Fatalf("legacy single PUT worker could claim the multipart repair: %t, %v", visibleToOlderWorker, err)
	}

	snapshot := scrapeReplication(t, NewMetricsHandler(store), policy)
	if snapshot.value(t, "repair_queue_items", "state", "ready") != 1 {
		t.Fatal("multipart repair must be runnable on its multipart retry schedule")
	}

	run := func(wantCode string) {
		t.Helper()
		mustExecContext(ctx, t, pool, "UPDATE object_replication_repairs SET multipart_available_at=now() WHERE id=$1", job.ID)
		runRepairTestWorkerContext(ctx, t, Worker{Store: Store{Pool: pool}, Placement: placement}, policy.ID)
		got, err := repair.Plan(ctx, request, false)
		if err != nil || got.ID != job.ID || got.Code != wantCode {
			t.Fatalf("expected %s after resume: %+v, %v", wantCode, got, err)
		}
	}
	run("multipart_creation_pending")
	run("multipart_part_pending")
	var uploadID string
	var guarded bool
	err = pool.QueryRow(ctx, `
SELECT r.upload_id::text,EXISTS(SELECT 1 FROM object_replication_multipart_guards g WHERE g.upload_id=r.upload_id)
FROM object_replication_repairs r WHERE r.id=$1`, job.ID).Scan(&uploadID, &guarded)
	if err != nil || !guarded || uploadID == original.ID {
		t.Fatalf("repair reused the original session or saved an unguarded upload: %s, %t, %v", uploadID, guarded, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE object_storage_multipart_uploads SET completion_dispatched=true WHERE id=$1", uploadID); err == nil {
		t.Fatal("an older executor dispatched the repair without checking destination custody")
	}
	run("multipart_completion_unavailable")
	var recorded string
	if err := pool.QueryRow(ctx, "SELECT target_version_id::text FROM object_replication_heads WHERE policy_id=$1 AND object_key=$2",
		policy.ID, request.Key).Scan(&recorded); err != nil || recorded != original.VersionID {
		t.Fatalf("uncertain completion advanced the recorded head: %s, %v", recorded, err)
	}
	run("")
	repaired, err := repair.Plan(ctx, request, true)
	if err != nil || repaired.State != "completed" || repaired.TargetVersion == "" || repaired.TargetVersion == original.VersionID {
		t.Fatalf("replacement worker did not recover the completed multipart repair: %+v, %v", repaired, err)
	}
	heads, err := workdb.New().ListReplicationScrubHeads(ctx, pool, workdb.ListReplicationScrubHeadsParams{
		PolicyID: policy.ID, EndKey: request.Key, PageSize: 1,
	})
	if err != nil || len(heads) != 1 || heads[0].TargetVersionID != repaired.TargetVersion ||
		heads[0].SizeBytes != int64(len(payload)) || !hasScrubProof(heads[0]) {
		t.Fatalf("multipart repair must provide version-bound scrub proof with the full payload size: %+v, %v", heads, err)
	}
	snapshot = scrapeReplication(t, NewMetricsHandler(store), policy)
	histogram := snapshot.metric(t, "repair_verification_seconds", "operation", "multipart").GetHistogram()
	if histogram.GetSampleCount() != 1 || snapshot.value(t, "repair_queue_items", "state", "ready") != 0 {
		t.Fatalf("multipart repair must record exactly one verification and drain its queue: %+v", histogram)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.creates != 2 || m.completions != 2 || m.session.ResumeFingerprint == original.ResumeFingerprint ||
		m.session.ID != uploadID || len(f.dst) != 1 || !bytes.Equal(f.dst[repaired.TargetVersion].data, source.data) {
		t.Fatalf("original copy and repair did not produce distinct sessions and one verified replacement: creates=%d completions=%d", m.creates, m.completions)
	}
	if len(m.partPuts) != 3 {
		t.Fatalf("unexpected number of repaired parts: %v", m.partPuts)
	}
	for part, puts := range m.partPuts {
		if puts != 1 {
			t.Errorf("repair uploaded accepted part %d %d times", part, puts)
		}
	}
}
