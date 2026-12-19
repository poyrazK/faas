package s3replication

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestScheduledReplicationAuditResumesAndReportsDrift(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	runner := AuditRunner{Store: store, Placement: placement}
	copier := Worker{Store: store, Placement: placement}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}

	const missingKey = "docs/000"
	const keys = auditPageSize + 1
	for i := range keys {
		key := fmt.Sprintf("docs/%03d", i)
		if _, err := seed.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, copier, policy.ID)
	}
	f.mu.Lock()
	delete(f.buckets[policy.TargetBucket], missingKey)
	f.mu.Unlock()

	run := func(r AuditRunner, want int) {
		t.Helper()
		pages, err := r.RunScheduled(ctx, policy.ID, 1)
		if err != nil || pages != want {
			t.Fatalf("scheduled audit pages = %d, want %d, err=%v", pages, want, err)
		}
	}
	run(runner, 0)
	if err := store.ConfigureAuditSchedule(ctx, policy.ID, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.AuditSchedule == nil || status.AuditSchedule.IntervalSeconds != 86400 ||
		!status.AuditSchedule.FreshnessDeadline.After(time.Now()) {
		t.Fatalf("opted-in policy missing schedule status: %+v, %v", status, err)
	}

	first := runner
	var competed bool
	first.Placement = auditProbePlacement{placement, func(ctx context.Context, app, bucket, key string) (Version, error) {
		if !competed {
			competed = true
			run(runner, 0)
		}
		return placement.Current(ctx, app, bucket, key)
	}}
	run(first, 1)
	partial, err := store.AuditReport(ctx, policy.ID, "", "")
	if err != nil || !competed || partial.CompletedAt != nil || partial.Pages != 1 ||
		partial.KeysReviewed != auditPageSize || partial.Missing != 1 || len(partial.Findings) != 1 {
		t.Fatalf("first batch must checkpoint one page and one finding: %+v, %v", partial, err)
	}

	// Simulate a scheduler that died while owning the next batch's lease.
	mustExec(t, pool, `UPDATE object_replication_audit_schedules
SET lease_token=$2,lease_until=now()+interval '3 minutes' WHERE policy_id=$1`, policy.ID, uuid.NewString())
	run(runner, 0)
	mustExec(t, pool, `UPDATE object_replication_audit_schedules SET lease_until=now()-interval '1 second' WHERE policy_id=$1`, policy.ID)
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	run(runner, 0)
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	replacement := AuditRunner{Store: Store{Pool: pool}, Placement: placement}
	run(replacement, 1)
	report, err := store.AuditReport(ctx, policy.ID, "", "")
	if err != nil || report.ID != partial.ID || report.CompletedAt == nil || report.Pages != 2 ||
		report.KeysReviewed != keys || report.Missing != 1 || len(report.Findings) != 1 || report.Findings[0].Key != missingKey {
		t.Fatalf("replacement must complete the same audit without duplicate findings: %+v, %v", report, err)
	}
	run(replacement, 0)

	scrape := func() replicationScrape {
		t.Helper()
		return scrapeReplication(t, NewMetricsHandler(Store{Pool: pool}), policy)
	}
	drift := scrape()
	if drift.value(t, "audit_schedule_enabled") != 1 || drift.value(t, "audit_active") != 0 ||
		drift.value(t, "audit_keys_reviewed") != keys || drift.value(t, "audit_findings", "finding", "missing") != 1 ||
		drift.value(t, "audit_last_completed_timestamp_seconds") <= 0 ||
		drift.value(t, "audit_freshness_deadline_timestamp_seconds") <= drift.value(t, "audit_last_completed_timestamp_seconds") {
		t.Fatal("completed audit must expose its coverage, freshness deadline, and confirmed drift")
	}
	for _, state := range []string{"ready", "delayed", "key_wait", "blocked"} {
		if drift.value(t, "queue_items", "origin", "live", "state", state) != 0 ||
			drift.value(t, "repair_queue_items", "state", state) != 0 {
			t.Fatalf("audit should detect drift without queuing copies or repairs in state %s", state)
		}
	}

	repair := RepairRunner{Store: store, Placement: placement}
	repairReq := RepairBatchRequest{PolicyID: policy.ID, AuditID: report.ID, Limit: 5}
	preview, err := repair.PlanBatch(ctx, repairReq, false)
	if err != nil || len(preview.Items) != 1 || preview.Items[0].Key != missingKey || preview.Items[0].Disposition != "eligible" {
		t.Fatalf("scheduled audit finding must appear in batch repair preview: %+v, %v", preview, err)
	}
	applied, err := repair.PlanBatch(ctx, repairReq, true)
	if err != nil || len(applied.Items) != 1 || applied.Items[0].Disposition != "enqueued" {
		t.Fatalf("could not enqueue eligible repair: %+v, %v", applied, err)
	}
	runRepairTestWorker(t, copier, policy.ID)

	mustExec(t, pool, "UPDATE object_replication_audits SET completed_at=now()-interval '25 hours' WHERE id=$1", report.ID)
	run(replacement, 1)
	running := scrape()
	if running.value(t, "audit_active") != 1 || running.value(t, "audit_findings", "finding", "missing") != 1 {
		t.Fatal("an unfinished follow-up must retain the last completed audit's findings")
	}
	run(replacement, 1)
	if scrape().value(t, "audit_findings", "finding", "missing") != 0 {
		t.Fatal("completed follow-up audit should clear repaired drift")
	}

	if err := store.ConfigureAuditSchedule(ctx, policy.ID, 0); err != nil {
		t.Fatal(err)
	}
	run(replacement, 0)
	if disabled := scrape(); disabled.value(t, "audit_schedule_enabled") != 0 ||
		disabled.value(t, "audit_freshness_deadline_timestamp_seconds") != 0 ||
		disabled.value(t, "audit_keys_reviewed") != keys {
		t.Fatal("disabling the schedule should remove its deadline and retain completed audit coverage")
	}
}

func TestManualReplicationAuditSatisfiesScheduledCadence(t *testing.T) {
	store, _, placement, req, _, _ := prepareMissingReplica(t)
	ctx := t.Context()
	if err := store.ConfigureAuditSchedule(ctx, req.PolicyID, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	runner := AuditRunner{Store: store, Placement: placement}
	if pages, err := runner.RunScheduled(ctx, req.PolicyID, 1); err != nil || pages != 0 {
		t.Fatalf("recent manual audit should satisfy the schedule: %d, %v", pages, err)
	}
	report, err := store.AuditReport(ctx, req.PolicyID, "", "")
	if err != nil || report.ID != req.AuditID || report.CompletedAt == nil {
		t.Fatalf("schedule unexpectedly started another audit: %+v, %v", report, err)
	}
}
