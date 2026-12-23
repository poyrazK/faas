package s3replication

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func completedMissingAudit(t *testing.T, store Store, placement APIPlacement, policyID string) string {
	t.Helper()
	runner := AuditRunner{Store: store, Placement: placement}
	id, err := runner.Start(t.Context(), policyID)
	if err != nil {
		t.Fatal(err)
	}
	done, err := runner.RunPage(t.Context(), policyID, id)
	if err != nil || !done {
		t.Fatalf("audit did not complete: %t, %v", done, err)
	}
	report, err := store.AuditReport(t.Context(), policyID, id, "")
	if err != nil || report.Missing != 1 || len(report.Findings) != 1 {
		t.Fatalf("expected one missing version: %+v, %v", report, err)
	}
	return id
}

func prepareMissingReplica(t *testing.T) (Store, *qualificationFixture, APIPlacement, RepairRequest, Version, qualificationObject) {
	t.Helper()
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	if err := store.Enroll(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key = "docs/repair"
	source, err := seed.put(t.Context(), key, "", strings.NewReader("original replica payload"))
	if err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)
	f.mu.Lock()
	missing := f.buckets[policy.TargetBucket][key][0].version
	delete(f.buckets[policy.TargetBucket], key)
	f.mu.Unlock()
	auditID := completedMissingAudit(t, store, placement, policy.ID)
	return store, f, placement, RepairRequest{PolicyID: policy.ID, AuditID: auditID, Key: key}, missing, source
}

func runRepairTestWorker(t *testing.T, worker Worker, policyID string) {
	t.Helper()
	runRepairTestWorkerContext(t.Context(), t, worker, policyID)
}

func runRepairTestWorkerContext(ctx context.Context, t *testing.T, worker Worker, policyID string) {
	t.Helper()
	if worked, err := worker.RunOnce(ctx, policyID); err != nil || !worked {
		t.Fatalf("worker did not process replication work: %t, %v", worked, err)
	}
}

func TestReplicationRepairPreservesHistoryAndRecoversLostAcknowledgment(t *testing.T) {
	store, f, placement, req, missing, source := prepareMissingReplica(t)
	ctx := t.Context()
	runner := RepairRunner{Store: store, Placement: placement}
	plan, err := runner.Plan(ctx, req, false)
	if err != nil || plan.ID != "" || plan.State != "eligible" || plan.MissingTargetVersion != missing.ID ||
		plan.SourceVersion != source.ID || plan.Size != source.Size {
		t.Fatalf("unexpected repair preview: %+v, %v", plan, err)
	}
	status, err := store.Status(ctx, req.PolicyID)
	if err != nil || len(status.Repairs) != 0 {
		t.Fatalf("preview enqueued repair work: %+v, %v", status, err)
	}
	secondAudit := completedMissingAudit(t, store, placement, req.PolicyID)
	job, err := runner.Plan(ctx, req, true)
	if err != nil || !immutableID(job.ID) || job.State != "pending" {
		t.Fatalf("repair apply failed: %+v, %v", job, err)
	}
	duplicate, err := runner.Plan(ctx, RepairRequest{PolicyID: req.PolicyID, AuditID: secondAudit, Key: req.Key}, true)
	if err != nil || duplicate.ID != job.ID {
		t.Fatalf("another audit created a second repair for the same missing version: %+v, %v", duplicate, err)
	}

	f.mu.Lock()
	f.delayTargetReceiptFor = req.Key
	f.mu.Unlock()
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, req.PolicyID)
	waiting, err := runner.Plan(ctx, req, true)
	if err != nil || waiting.ID != job.ID || waiting.State != "pending" || waiting.Code != "awaiting_write_receipt" {
		t.Fatalf("lost acknowledgment did not leave the original repair pending: %+v, %v", waiting, err)
	}
	var uploadID, recordedVersion, originalVersion string
	err = store.Pool.QueryRow(ctx, `
SELECT r.upload_id::text,h.target_version_id::text,w.target_version_id::text
FROM object_replication_repairs r
JOIN object_replication_heads h ON h.policy_id=r.policy_id AND h.object_key=r.object_key
JOIN object_replication_work w ON w.policy_id=r.policy_id AND w.source_version_id=r.source_version_id
WHERE r.id=$1`, job.ID).Scan(&uploadID, &recordedVersion, &originalVersion)
	if err != nil || !immutableID(uploadID) || recordedVersion != missing.ID || originalVersion != missing.ID {
		t.Fatalf("unsettled upload advanced the replica or rewrote history: %s, %s, %s, %v", uploadID, recordedVersion, originalVersion, err)
	}

	// Live writes can queue while repair recovers. The same key waits and an
	// unrelated key can copy through the ordinary worker.
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: f.policy}
	if _, err := seed.put(ctx, req.Key, source.ETag, strings.NewReader("later overwrite")); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.put(ctx, "docs/unrelated", "", strings.NewReader("independent copy")); err != nil {
		t.Fatal(err)
	}
	// Use an explicit future timestamp so a slow database cannot make this
	// assertion race the worker's scheduled receipt polling window.
	mustExec(t, store.Pool, "UPDATE object_replication_repairs SET available_at=now()+interval '5 minutes' WHERE id=$1", job.ID)
	replacement := Worker{Store: Store{Pool: store.Pool}, Placement: placement}
	runRepairTestWorker(t, replacement, req.PolicyID)
	f.mu.Lock()
	history := f.buckets[f.policy.TargetBucket][req.Key]
	other := len(f.buckets[f.policy.TargetBucket]["docs/unrelated"])
	f.mu.Unlock()
	if len(history) != 1 || other != 1 {
		t.Fatalf("expected one replacement and one independent copy, got %d and %d", len(history), other)
	}
	version := history[0].version

	mustExec(t, store.Pool, "UPDATE object_upload_completions SET status='completed',write_phase='settled',version_id=$2,etag=$3 WHERE id=$1",
		uploadID, version.ID, version.ETag)
	mustExec(t, store.Pool, "UPDATE object_replication_repairs SET available_at=now() WHERE id=$1", job.ID)
	runRepairTestWorker(t, replacement, req.PolicyID)
	repaired, err := runner.Plan(ctx, req, true)
	if err != nil || repaired.ID != job.ID || repaired.State != "completed" || repaired.TargetVersion != version.ID {
		t.Fatalf("replacement worker did not settle the original repair: %+v, %v", repaired, err)
	}
	err = store.Pool.QueryRow(ctx, `
SELECT h.target_version_id::text,w.target_version_id::text
FROM object_replication_heads h JOIN object_replication_work w
  ON w.policy_id=h.policy_id AND w.source_version_id=h.source_version_id
WHERE h.policy_id=$1 AND h.object_key=$2`, req.PolicyID, req.Key).Scan(&recordedVersion, &originalVersion)
	if err != nil || recordedVersion != version.ID || originalVersion != missing.ID {
		t.Fatalf("repair did not preserve original history and publish the new head: %s, %s, %v", recordedVersion, originalVersion, err)
	}
	f.mu.Lock()
	history = f.buckets[f.policy.TargetBucket][req.Key]
	f.delayTargetReceiptFor = ""
	f.mu.Unlock()
	if len(history) != 1 || string(history[0].data) != "original replica payload" {
		t.Fatalf("receipt recovery wrote a duplicate or changed replica: %+v", history)
	}
	runRepairTestWorker(t, replacement, req.PolicyID)
	f.mu.Lock()
	defer f.mu.Unlock()
	history = f.buckets[f.policy.TargetBucket][req.Key]
	if len(history) != 2 || string(history[1].data) != "later overwrite" {
		t.Fatalf("same-key work failed to resume after verification: %+v", history)
	}
}

type repairRacePlacement struct {
	Placement
	duringPrepare func()
	beforeSend    func()
	settleReject  func(string)
}

func (p repairRacePlacement) Stage(ctx context.Context, work Work) (StagedPayload, error) {
	staged, err := p.Placement.Stage(ctx, work)
	if err != nil {
		return staged, err
	}
	prepare := staged.Prepare
	staged.Prepare = func(ctx context.Context, match string) (PreparedWrite, error) {
		write, err := prepare(ctx, match)
		if err != nil {
			return write, err
		}
		if p.duringPrepare != nil {
			p.duringPrepare()
			return write, nil
		}
		send := write.Send
		write.Send = func(ctx context.Context) error {
			p.beforeSend()
			err := send(ctx)
			if err != nil {
				p.settleReject(write.ID)
			}
			return err
		}
		return write, nil
	}
	return staged, nil
}

func TestReplicationRepairPreservesCompetingDestinationVersions(t *testing.T) {
	for _, marker := range []bool{false, true} {
		name := "data_created_after_final_read"
		if marker {
			name = "marker_seen_after_upload_admission"
		}
		t.Run(name, func(t *testing.T) {
			store, f, placement, req, missing, _ := prepareMissingReplica(t)
			ctx := t.Context()
			runner := RepairRunner{Store: store, Placement: placement}
			job, err := runner.Plan(ctx, req, true)
			if err != nil {
				t.Fatal(err)
			}
			competing := Version{ID: uuid.NewString(), ETag: `"another-writer"`, Deleted: marker}
			if marker {
				competing.ETag = ""
			}
			publish := func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.buckets[f.policy.TargetBucket][req.Key] = []fixtureObject{{version: competing}}
			}
			race := repairRacePlacement{Placement: placement}
			if marker {
				race.duringPrepare = publish
			} else {
				race.beforeSend = publish
				race.settleReject = func(id string) {
					// The local provider enforces the signed conditional request.
					// Model the control plane's terminal journal for its rejection.
					mustExec(t, store.Pool, "UPDATE object_upload_completions SET status='rejected',write_phase='settled',version_id='',etag='' WHERE id=$1", id)
				}
			}
			runRepairTestWorker(t, Worker{Store: store, Placement: race}, req.PolicyID)
			blocked, err := runner.Plan(ctx, req, true)
			if err != nil || blocked.ID != job.ID || blocked.State != "blocked" || blocked.Code != "destination_conflict" {
				t.Fatalf("repair failed to block on the competing version: %+v, %v", blocked, err)
			}
			got, err := placement.Current(ctx, f.policy.App, f.policy.TargetBucket, req.Key)
			if err != nil || got != competing {
				t.Fatalf("competing destination was changed: %+v, %v", got, err)
			}
			var recorded string
			err = store.Pool.QueryRow(ctx, "SELECT target_version_id::text FROM object_replication_heads WHERE policy_id=$1 AND object_key=$2",
				req.PolicyID, req.Key).Scan(&recorded)
			if err != nil || recorded != missing.ID {
				t.Fatalf("conflict advanced the recorded replica: %q, %v", recorded, err)
			}
			if err := store.RetryRepair(ctx, req.PolicyID, job.ID); err != nil {
				t.Fatal(err)
			}
			pending, err := runner.Plan(ctx, req, false)
			if err != nil || pending.State != "pending" || pending.Attempts != 0 {
				t.Fatalf("operator retry did not keep and reset the repair: %+v, %v", pending, err)
			}
		})
	}
}

func TestReplicationRepairRejectsOccupiedDestinationAtAdmission(t *testing.T) {
	store, f, placement, req, _, _ := prepareMissingReplica(t)
	f.mu.Lock()
	f.buckets[f.policy.TargetBucket][req.Key] = []fixtureObject{{version: Version{ID: uuid.NewString(), Deleted: true}}}
	f.mu.Unlock()
	runner := RepairRunner{Store: store, Placement: placement}
	if job, err := runner.Plan(t.Context(), req, true); !errors.Is(err, ErrRepairConflict) || job.ID != "" {
		t.Fatalf("repair admitted against a current delete marker: %+v, %v", job, err)
	}
	status, err := store.Status(t.Context(), req.PolicyID)
	if err != nil || len(status.Repairs) != 0 {
		t.Fatalf("rejected admission left a repair job: %+v, %v", status, err)
	}
}
