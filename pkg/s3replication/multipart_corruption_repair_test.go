package s3replication

import (
	"bytes"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMultipartCorruptionRepairResumesAndRetainsDamagedVersion(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newMultipartFixture(t, newFixturePlacement(t, pool, policy, account, app))
	f.dropAcks = false
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	payload := bytes.Repeat([]byte{0x7a}, singlePutLimit+1024)
	f.publishBytes(ctx, t, "corrupt-multipart-replica", true, payload)
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)

	const key = "docs/file"
	const damagedNativeVersion = "native-damaged-version"
	f.mu.Lock()
	original := f.session
	damaged := f.dst[original.VersionID]
	if len(damaged.data) == 0 {
		f.mu.Unlock()
		t.Fatal("original multipart upload did not complete")
	}
	damaged.data[0] ^= 1
	f.session = api.ObjectMultipartUpload{}
	f.parts, f.partPuts = map[int32][]byte{}, map[int32]int{}
	f.ifMatch, f.dropAcks = damaged.version.ETag, true
	f.mu.Unlock()
	mustExec(t, pool, "INSERT INTO object_version_references(id,bucket_id,object_key,native_version_id,versions_observed) VALUES($1,$2,$3,$4,true)",
		original.VersionID, policy.TargetBucket, key, damagedNativeVersion)

	scrub := ScrubRunner{Store: store, Placement: placement}
	runScrub := func() ScrubReport {
		t.Helper()
		id, err := scrub.Start(ctx, policy.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := scrub.RunBatch(ctx, policy.ID, id, int64(len(payload))+1); err != nil {
			t.Fatal(err)
		}
		report, err := store.ScrubReport(ctx, policy.ID, id, "")
		if err != nil || report.CompletedAt == nil {
			t.Fatalf("scrub did not complete: %+v, %v", report, err)
		}
		return report
	}
	report := runScrub()
	if len(report.Findings) != 1 ||
		report.Findings[0] != (ScrubFinding{Key: key, TargetVersionID: original.VersionID, Code: "checksum_mismatch"}) {
		t.Fatalf("scrub did not confirm large replica corruption: %+v", report)
	}

	runner := RepairRunner{Store: store, Placement: placement}
	req := CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: report.ID, Key: key}
	preview, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || preview.State != "eligible" || preview.ID != "" || preview.Size != int64(len(payload)) {
		t.Fatalf("unexpected multipart corruption repair preview: %+v, %v", preview, err)
	}
	job, err := runner.PlanCorruption(ctx, req, true)
	if err != nil || job.State != "pending" || job.NextRetryAt == nil || job.NextRetryAt.IsZero() {
		t.Fatalf("multipart corruption repair was not scheduled: %+v, %v", job, err)
	}
	if again, err := runner.PlanCorruption(ctx, req, true); err != nil || again.ID != job.ID {
		t.Fatalf("repeated apply changed the repair ID: %+v, %v", again, err)
	}

	if _, err := pool.Exec(ctx, "UPDATE object_replication_repairs SET corruption_available_at=now() WHERE id=$1", job.ID); err == nil {
		t.Fatal("an older retry could rearm the multipart corruption repair")
	}

	run := func(wantCode string) {
		t.Helper()
		mustExecContext(ctx, t, pool, "UPDATE object_replication_repairs SET multipart_corruption_available_at=now() WHERE id=$1", job.ID)
		var legacyDue bool
		err := pool.QueryRow(ctx, `SELECT coalesce(corruption_available_at,multipart_available_at,available_at)<=now()
FROM object_replication_repairs WHERE id=$1`, job.ID).Scan(&legacyDue)
		if err != nil || legacyDue {
			t.Fatalf("an older worker could claim multipart corruption repair: %t, %v", legacyDue, err)
		}
		runRepairTestWorkerContext(ctx, t, Worker{Store: Store{Pool: pool}, Placement: placement}, policy.ID)
		got, err := runner.PlanCorruption(ctx, req, false)
		if err != nil || got.ID != job.ID || got.Code != wantCode {
			t.Fatalf("expected %q after resume: %+v, %v", wantCode, got, err)
		}
	}
	run("multipart_creation_pending")
	run("multipart_part_pending")
	var uploadID, guardedNative string
	err = pool.QueryRow(ctx, `
SELECT r.upload_id::text,g.expected_native_version_id
FROM object_replication_repairs r JOIN object_replication_multipart_guards g ON g.upload_id=r.upload_id
WHERE r.id=$1`, job.ID).Scan(&uploadID, &guardedNative)
	if err != nil || uploadID == original.ID || guardedNative != damagedNativeVersion {
		t.Fatalf("repair did not bind a distinct upload to the damaged native version: %s, %s, %v", uploadID, guardedNative, err)
	}
	run("multipart_completion_unavailable")
	var recorded string
	err = pool.QueryRow(ctx, "SELECT target_version_id::text FROM object_replication_heads WHERE policy_id=$1 AND object_key=$2",
		policy.ID, key).Scan(&recorded)
	if err != nil || recorded != original.VersionID {
		t.Fatalf("uncertain completion advanced the replica head: %s, %v", recorded, err)
	}
	run("")
	done, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || done.State != "completed" || done.TargetVersion == original.VersionID || !immutableID(done.TargetVersion) {
		t.Fatalf("worker did not verify the recovered replacement: %+v, %v", done, err)
	}

	f.mu.Lock()
	validHistory := f.creates == 2 && f.completions == 2 && f.session.ID == uploadID && len(f.dst) == 2 &&
		!bytes.Equal(f.dst[original.VersionID].data, payload) && bytes.Equal(f.dst[done.TargetVersion].data, payload)
	reusedParts := len(f.partPuts) == int(f.session.PartCount)
	for _, puts := range f.partPuts {
		reusedParts = reusedParts && puts == 1
	}
	f.mu.Unlock()
	if !validHistory || !reusedParts {
		t.Fatal("repair recovery changed history or resent an accepted part")
	}
	clean := runScrub()
	if clean.Verified != 1 || clean.Mismatches != 0 || len(clean.Findings) != 0 {
		t.Fatalf("follow-up scrub did not verify the recovered multipart version: %+v", clean)
	}
}

func TestUnsupportedMultipartRepairYieldsToVerifiedReplacement(t *testing.T) {
	store, f, placement, req, original, source := prepareMissingReplica(t)
	ctx := t.Context()
	job, err := (RepairRunner{Store: store, Placement: placement}).Plan(ctx, req, true)
	if err != nil || job.State != "pending" {
		t.Fatalf("missing replica repair was not queued: %+v, %v", job, err)
	}

	// Re-create a blocked repair with a preparation still awaiting
	// reconciliation. Its destination must continue to fence the key.
	mustExec(t, store.Pool, `
UPDATE object_replication_repairs
SET state='blocked',error_code='multipart_unsupported',size_bytes=0,available_at='infinity',
    multipart_size_bytes=$2,multipart_available_at=now(),multipart_checkpoint='{"preparing":{}}'
WHERE id=$1`, job.ID, singlePutLimit+1)

	// A newer source can replace the recorded destination when it still
	// holds the fenced version, as with a checksum repair.
	f.mu.Lock()
	f.buckets[f.policy.TargetBucket][req.Key] = []fixtureObject{
		{version: original, data: []byte("original replica payload")},
	}
	f.mu.Unlock()
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: f.policy}
	replacement, err := seed.put(ctx, req.Key, source.ETag, strings.NewReader("replacement"))
	if err != nil {
		t.Fatal(err)
	}
	worker := Worker{Store: store, Placement: placement}
	if worked, err := worker.RunOnce(ctx, req.PolicyID); err != nil || worked {
		t.Fatalf("an unresolved preparation must fence the replacement: %t, %v", worked, err)
	}
	mustExec(t, store.Pool, "UPDATE object_replication_repairs SET multipart_checkpoint=NULL WHERE id=$1", job.ID)
	metrics := scrapeReplication(t, NewMetricsHandler(store), f.policy)
	if got := metrics.value(t, "queue_items", "origin", "live", "state", "ready"); got != 1 {
		t.Fatalf("unadmitted unsupported repair still fences queue metrics: %v", got)
	}
	runRepairTestWorker(t, worker, req.PolicyID)
	var state, sourceVersion string
	err = store.Pool.QueryRow(ctx, `
SELECT r.state,h.source_version_id::text
FROM object_replication_repairs r
JOIN object_replication_heads h ON h.policy_id=r.policy_id AND h.object_key=r.object_key
WHERE r.id=$1`, job.ID).Scan(&state, &sourceVersion)
	if err != nil || state != "superseded" || sourceVersion != replacement.ID {
		t.Fatalf("verified replacement did not retire the unsupported repair: %s, %s, %v", state, sourceVersion, err)
	}
}
