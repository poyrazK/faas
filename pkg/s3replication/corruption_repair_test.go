package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const corruptionRepairPayload = "original replica payload"

func prepareCorruptionRepair(t *testing.T) (Store, *qualificationFixture, APIPlacement, CorruptionRepairRequest, Version) {
	t.Helper()
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/corrupt"
	if _, err := seed.put(ctx, key, "", strings.NewReader(corruptionRepairPayload)); err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	f.mu.Lock()
	target := &f.buckets[policy.TargetBucket][key][0]
	damaged := target.version
	target.data = append([]byte(nil), target.data...)
	target.data[0] ^= 1
	f.mu.Unlock()

	scrub := ScrubRunner{Store: store, Placement: placement}
	id, err := scrub.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scrub.RunBatch(ctx, policy.ID, id, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	report, err := store.ScrubReport(ctx, policy.ID, id, "")
	if err != nil || report.CompletedAt == nil || len(report.Findings) != 1 ||
		report.Findings[0] != (ScrubFinding{Key: key, TargetVersionID: damaged.ID, Code: "checksum_mismatch"}) {
		t.Fatalf("expected one confirmed corrupt replica: %+v, %v", report, err)
	}
	return store, f, placement, CorruptionRepairRequest{PolicyID: policy.ID, ScrubID: id, Key: key}, damaged
}

func TestCorruptionRepairRecoversReceiptAndRetainsDamagedVersion(t *testing.T) {
	store, f, placement, req, damaged := prepareCorruptionRepair(t)
	ctx := t.Context()
	runner := RepairRunner{Store: store, Placement: placement}
	preview, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || preview.State != "eligible" || preview.ID != "" || preview.ScrubID != req.ScrubID ||
		preview.DamagedTargetVersion != damaged.ID || preview.Size != int64(len(corruptionRepairPayload)) {
		t.Fatalf("unexpected corruption repair preview: %+v, %v", preview, err)
	}
	status, err := store.Status(ctx, req.PolicyID)
	if err != nil || len(status.Repairs) != 0 {
		t.Fatalf("preview must not enqueue a repair: %+v, %v", status, err)
	}
	job, err := runner.PlanCorruption(ctx, req, true)
	if err != nil || !immutableID(job.ID) || job.State != "pending" {
		t.Fatalf("apply failed to enqueue corruption repair: %+v, %v", job, err)
	}
	again, err := runner.PlanCorruption(ctx, req, true)
	if err != nil || again.ID != job.ID {
		t.Fatalf("replay created a second repair identity: %+v, %v", again, err)
	}
	var legacyDue bool
	if err := store.Pool.QueryRow(ctx, "SELECT coalesce(multipart_available_at,available_at)<=now() FROM object_replication_repairs WHERE id=$1", job.ID).
		Scan(&legacyDue); err != nil || legacyDue {
		t.Fatalf("old worker claim can see corruption repair: %t, %v", legacyDue, err)
	}
	if _, err := store.Pool.Exec(ctx, "UPDATE object_replication_repairs SET available_at=now() WHERE id=$1", job.ID); err == nil {
		t.Fatal("old retry can put a corruption repair on the legacy queue")
	}

	f.mu.Lock()
	f.delayTargetReceiptFor = req.Key
	f.mu.Unlock()
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, req.PolicyID)
	waiting, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || waiting.ID != job.ID || waiting.State != "pending" || waiting.Code != "awaiting_write_receipt" {
		t.Fatalf("lost response did not keep the tracked repair pending: %+v, %v", waiting, err)
	}
	var uploadID, headVersion string
	if err := store.Pool.QueryRow(ctx, `
SELECT r.upload_id::text,h.target_version_id::text
FROM object_replication_repairs r JOIN object_replication_heads h ON h.policy_id=r.policy_id AND h.object_key=r.object_key
WHERE r.id=$1`, job.ID).Scan(&uploadID, &headVersion); err != nil || !immutableID(uploadID) || headVersion != damaged.ID {
		t.Fatalf("unsettled receipt advanced the recorded replica: %s, %s, %v", uploadID, headVersion, err)
	}

	f.mu.Lock()
	history := f.buckets[f.policy.TargetBucket][req.Key]
	f.mu.Unlock()
	if len(history) != 2 || history[0].version.ID != damaged.ID || string(history[0].data) == corruptionRepairPayload ||
		string(history[1].data) != corruptionRepairPayload {
		t.Fatalf("expected damaged bytes in history and one healthy replacement: %+v", history)
	}
	replacement := history[1].version
	mustExec(t, store.Pool, "UPDATE object_upload_completions SET status='completed',write_phase='settled',version_id=$2,etag=$3 WHERE id=$1",
		uploadID, replacement.ID, replacement.ETag)
	mustExec(t, store.Pool, "UPDATE object_replication_repairs SET corruption_available_at=now() WHERE id=$1", job.ID)
	runRepairTestWorker(t, Worker{Store: Store{Pool: store.Pool}, Placement: placement}, req.PolicyID)

	finished, err := runner.PlanCorruption(ctx, req, true)
	if err != nil || finished.State != "completed" || finished.ID != job.ID || finished.TargetVersion != replacement.ID {
		t.Fatalf("replacement worker did not verify the saved receipt: %+v, %v", finished, err)
	}
	f.mu.Lock()
	versions := len(f.buckets[f.policy.TargetBucket][req.Key])
	f.mu.Unlock()
	if versions != 2 {
		t.Fatalf("receipt recovery wrote another version: %d", versions)
	}
	scrub := ScrubRunner{Store: store, Placement: placement}
	cleanID, err := scrub.Start(ctx, req.PolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scrub.RunBatch(ctx, req.PolicyID, cleanID, DefaultScrubReadBudget); err != nil {
		t.Fatal(err)
	}
	clean, err := store.ScrubReport(ctx, req.PolicyID, cleanID, "")
	if err != nil || clean.CompletedAt == nil || clean.Verified != 1 || clean.Mismatches != 0 || len(clean.Findings) != 0 {
		t.Fatalf("follow-up scrub did not verify the repaired version: %+v, %v", clean, err)
	}
}

func TestCorruptionRepairRejectsCompetingVersionWithSameETag(t *testing.T) {
	store, f, placement, req, damaged := prepareCorruptionRepair(t)
	ctx := t.Context()
	runner := RepairRunner{Store: store, Placement: placement}
	job, err := runner.PlanCorruption(ctx, req, true)
	if err != nil {
		t.Fatal(err)
	}
	competitor := Version{ID: uuid.NewString(), ETag: damaged.ETag}
	racing := repairRacePlacement{Placement: placement, duringPrepare: func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		history := f.buckets[f.policy.TargetBucket][req.Key]
		f.buckets[f.policy.TargetBucket][req.Key] = append(history, fixtureObject{
			version: competitor, data: []byte("competing data"),
		})
	}}
	runRepairTestWorker(t, Worker{Store: store, Placement: racing}, req.PolicyID)
	blocked, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || blocked.ID != job.ID || blocked.State != "blocked" || blocked.Code != "destination_conflict" {
		t.Fatalf("same-ETag competing version should block the repair: %+v, %v", blocked, err)
	}
	var uploadID, phase string
	if err := store.Pool.QueryRow(ctx, `
SELECT r.upload_id::text,c.write_phase FROM object_replication_repairs r
JOIN object_upload_completions c ON c.id=r.upload_id WHERE r.id=$1`, job.ID).Scan(&uploadID, &phase); err != nil || phase != "prepared" {
		t.Fatalf("repair sent bytes after detecting the competing head: %s, %s, %v", uploadID, phase, err)
	}
	f.mu.Lock()
	prepared := f.writes[uploadID].req
	history := f.buckets[f.policy.TargetBucket][req.Key]
	f.mu.Unlock()
	if prepared.IfMatch != damaged.ETag || prepared.IfNoneMatch != "" ||
		len(history) != 2 || history[1].version != competitor || string(history[1].data) != "competing data" {
		t.Fatalf("expected a guarded replacement and intact competing version: request=%+v history=%+v", prepared, history)
	}
}

func TestCorruptionRepairRechecksSourceProofBeforeWriting(t *testing.T) {
	store, f, placement, req, _ := prepareCorruptionRepair(t)
	ctx := t.Context()
	runner := RepairRunner{Store: store, Placement: placement}
	corruptSource := func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		head := &f.buckets[f.policy.SourceBucket][req.Key][0]
		head.data = append([]byte(nil), head.data...)
		head.data[0] ^= 1
	}
	corruptSource()
	if _, err := runner.PlanCorruption(ctx, req, true); !errors.Is(err, ErrRepairConflict) {
		t.Fatalf("apply accepted source bytes that differ from the saved proof: %v", err)
	}
	corruptSource()
	job, err := runner.PlanCorruption(ctx, req, true)
	if err != nil || job.State != "pending" {
		t.Fatalf("healthy pinned source failed admission: %+v, %v", job, err)
	}
	corruptSource()
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, req.PolicyID)
	blocked, err := runner.PlanCorruption(ctx, req, false)
	if err != nil || blocked.State != "blocked" || blocked.Code != "source_checksum_mismatch" {
		t.Fatalf("worker did not block corrupted source bytes: %+v, %v", blocked, err)
	}
	var prepared bool
	if err := store.Pool.QueryRow(ctx, "SELECT upload_id IS NOT NULL FROM object_replication_repairs WHERE id=$1", job.ID).
		Scan(&prepared); err != nil || prepared {
		t.Fatalf("worker requested a write before verifying source proof: %t, %v", prepared, err)
	}
}

type pacedCorruptionRepairSource struct {
	Placement
	check func(context.Context, Work)
}

func (p pacedCorruptionRepairSource) Stage(ctx context.Context, w Work) (StagedPayload, error) {
	p.check(ctx, w)
	return StagedPayload{
		Proof: Proof{SHA256: checksumBytes([]byte(corruptionRepairPayload))}, Close: func() {},
	}, nil
}

func TestCorruptionRepairAdmissionAllowsPacedSourceRead(t *testing.T) {
	store, _, placement, req, _ := prepareCorruptionRepair(t)
	mustExec(t, store.Pool, "UPDATE object_replication_work SET size_bytes=$2 WHERE policy_id=$1", req.PolicyID, int64(MaxPilotObjectBytes))
	batch := CorruptionRepairBatchRequest{PolicyID: req.PolicyID, ScrubID: req.ScrubID, Limit: 1, MaxBytes: MaxPilotObjectBytes + 1}
	minimum := time.Duration(MaxPilotObjectBytes/api.MinObjectGatewayTransferBytesPerSecond) * time.Second
	ctx := t.Context()
	var leaseQuery string
	reads := 0
	runner := RepairRunner{Store: store, Placement: pacedCorruptionRepairSource{Placement: placement, check: func(readCtx context.Context, w Work) {
		reads++
		deadline, bounded := readCtx.Deadline()
		if !bounded || time.Until(deadline) < minimum || w.Size != MaxPilotObjectBytes {
			t.Fatalf("1 GiB source read needs %s, got %s for %d bytes", minimum, time.Until(deadline), w.Size)
		}
		if leaseQuery == "" {
			return
		}
		var leaseSeconds float64
		err := store.Pool.QueryRow(readCtx, leaseQuery, req.PolicyID).Scan(&leaseSeconds)
		lease := time.Duration(leaseSeconds * float64(time.Second))
		if err != nil || lease <= multipartLeaseDuration-time.Minute || lease > multipartLeaseDuration {
			t.Fatalf("scheduled reads must start with a short renewable lease: %s, %v", lease, err)
		}
	}}}
	if result, err := runner.PlanCorruption(ctx, req, false); err != nil || result.State != "eligible" {
		t.Fatalf("single repair did not admit the paced source: %+v, %v", result, err)
	}
	if result, err := runner.PlanCorruptionBatch(ctx, batch, false); err != nil || len(result.Items) != 1 ||
		result.Items[0].Disposition != "eligible" {
		t.Fatalf("batch repair did not admit the paced source: %+v, %v", result, err)
	}
	if err := store.ConfigureRepairPreviewSchedule(ctx, req.PolicyID, RepairPreviewScheduleConfig{
		Enabled: true, Limit: batch.Limit, MaxBytes: batch.MaxBytes,
	}); err != nil {
		t.Fatal(err)
	}
	leaseQuery = "SELECT extract(epoch FROM lease_until-clock_timestamp())::float8 FROM object_replication_repair_preview_schedules WHERE policy_id=$1"
	if result, err := runner.RunScheduledPreview(ctx, req.PolicyID); err != nil || result == nil || result.Outcomes.Eligible != 1 {
		t.Fatalf("scheduled preview did not admit the paced source: %+v, %v", result, err)
	}
	if err := store.ConfigureAutoRepairSchedule(ctx, req.PolicyID, AutoRepairScheduleConfig{
		Enabled: true, Limit: batch.Limit, MaxBytes: batch.MaxBytes, HourlyLimit: 1,
	}); err != nil {
		t.Fatal(err)
	}
	leaseQuery = "SELECT extract(epoch FROM lease_until-clock_timestamp())::float8 FROM object_replication_auto_repair_schedules WHERE policy_id=$1"
	if result, err := runner.RunScheduledAutoRepair(ctx, req.PolicyID); err != nil || result == nil || result.Outcomes.Enqueued != 1 {
		t.Fatalf("automatic repair did not queue the paced source: %+v, %v", result, err)
	}
	if reads != 4 {
		t.Fatalf("expected all four admission paths to verify the source, got %d reads", reads)
	}
}
