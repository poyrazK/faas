package s3replication

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestScheduledSourceAuditResumesAndClearsReplayedGap(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	source := SourceAuditRunner{Store: store, Placement: placement}
	destination := AuditRunner{Store: store, Placement: placement}
	run := func(r SourceAuditRunner, want int) {
		t.Helper()
		if pages, err := r.RunScheduled(ctx, policy.ID, 1); err != nil || pages != want {
			t.Fatalf("scheduled source audit pages = %d, want %d, err=%v", pages, want, err)
		}
	}
	scrape := func() replicationScrape {
		t.Helper()
		return scrapeReplication(t, NewMetricsHandler(Store{Pool: pool}), policy)
	}
	run(source, 0)
	if err := store.ConfigureSourceAuditSchedule(ctx, policy.ID, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureAuditSchedule(ctx, policy.ID, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	run(source, 0)
	waiting := scrape()
	if waiting.value(t, "source_audit_schedule_enabled") != 1 ||
		waiting.value(t, "source_audit_freshness_deadline_timestamp_seconds") != 0 {
		t.Fatal("source schedule must wait for backfill before starting its freshness deadline")
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.SourceAuditSchedule == nil || status.SourceAuditSchedule.IntervalSeconds != 86400 ||
		!status.SourceAuditSchedule.FreshnessDeadline.IsZero() ||
		status.AuditSchedule == nil || status.AuditSchedule.IntervalSeconds != 172800 || status.AuditSchedule.FreshnessDeadline.IsZero() {
		t.Fatalf("independent schedule status before backfill is incorrect: %+v, %v", status, err)
	}

	backfill := BackfillRunner{Store: store, Placement: placement}
	if done, err := backfill.RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("empty baseline should finish backfill: %t, %v", done, err)
	}
	if deadline := scrape().value(t, "source_audit_freshness_deadline_timestamp_seconds"); deadline <= float64(time.Now().Unix()) {
		t.Fatalf("post-backfill source deadline = %v, want a future timestamp", deadline)
	}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const keys = auditPageSize + 1
	missed := publishSourceReplayGap(t, seed, "docs/000")
	copier := Worker{Store: store, Placement: placement}
	for i := 1; i < keys; i++ {
		key := fmt.Sprintf("docs/%03d", i)
		if _, err := seed.put(ctx, key, "", strings.NewReader(key)); err != nil {
			t.Fatal(err)
		}
		runRepairTestWorker(t, copier, policy.ID)
	}

	// A destination worker holding its independent lease must not delay source scans.
	destinationToken := uuid.NewString()
	mustExec(t, pool, `UPDATE object_replication_audit_schedules
SET lease_token=$2,lease_until=now()+interval '10 minutes' WHERE policy_id=$1`, policy.ID, destinationToken)
	run(source, 1)
	var retainedToken string
	if err := pool.QueryRow(ctx, "SELECT lease_token::text FROM object_replication_audit_schedules WHERE policy_id=$1", policy.ID).
		Scan(&retainedToken); err != nil || retainedToken != destinationToken {
		t.Fatalf("source audit disturbed the destination lease: %q, %v", retainedToken, err)
	}
	if pages, err := destination.RunScheduled(ctx, policy.ID, 1); err != nil || pages != 0 {
		t.Fatalf("destination scheduler should still honor its lease: %d, %v", pages, err)
	}

	partial, err := store.SourceAuditReport(ctx, policy.ID, "", "")
	if err != nil || partial.CompletedAt != nil || partial.Pages != 1 ||
		partial.KeysReviewed != auditPageSize || partial.Gaps != 1 || len(partial.Findings) != 1 {
		t.Fatalf("first scheduled source batch did not checkpoint its findings: %+v, %v", partial, err)
	}
	if gaps := scrape().value(t, "source_audit_keys", "state", "gap"); gaps != 0 {
		t.Fatalf("unfinished scan published %v gaps", gaps)
	}
	// Simulate an interrupted process that died while holding the next batch lease.
	mustExec(t, pool, `UPDATE object_replication_source_audit_schedules
SET lease_token=$2,lease_until=now()+interval '3 minutes' WHERE policy_id=$1`, policy.ID, uuid.NewString())
	replacement := SourceAuditRunner{Store: Store{Pool: pool}, Placement: placement}
	run(replacement, 0)
	mustExec(t, pool, "UPDATE object_replication_source_audit_schedules SET lease_until=now()-interval '1 second' WHERE policy_id=$1", policy.ID)
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	run(replacement, 0)
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	run(replacement, 1)
	report, err := store.SourceAuditReport(ctx, policy.ID, "", "")
	if err != nil || report.ID != partial.ID || report.CompletedAt == nil || report.Pages != 2 ||
		report.KeysReviewed != keys || report.Gaps != 1 || len(report.Findings) != 1 ||
		report.Findings[0].SourceVersionID != missed.ID {
		t.Fatalf("replacement did not finish the same audit without duplicating findings: %+v, %v", report, err)
	}
	run(replacement, 0)
	gap := scrape()
	if gap.value(t, "source_audit_keys", "state", "gap") != 1 ||
		gap.value(t, "source_audit_after_backfill") != 1 ||
		gap.value(t, "queue_items", "origin", "live", "state", "ready") != 0 ||
		gap.value(t, "repair_queue_items", "state", "ready") != 0 {
		t.Fatal("completed source audit must expose confirmed drift independently of the queues")
	}

	replay := SourceReplayRunner{Store: store, Placement: placement}
	applied, err := replay.PlanBatch(ctx, SourceReplayRequest{PolicyID: policy.ID, AuditID: report.ID, Limit: 1}, true)
	if err != nil || len(applied.Items) != 1 || applied.Items[0].Disposition != "enqueued" {
		t.Fatalf("operator replay did not enqueue the missed copy: %+v, %v", applied, err)
	}
	runRepairTestWorker(t, copier, policy.ID)

	// Advance the schedule through one elapsed interval without waiting a day.
	mustExec(t, pool, "UPDATE object_replication_backfills SET completed_at=now()-interval '3 days' WHERE policy_id=$1", policy.ID)
	mustExec(t, pool, "UPDATE object_replication_source_audit_schedules SET configured_at=now()-interval '2 days' WHERE policy_id=$1", policy.ID)
	mustExec(t, pool, `UPDATE object_replication_source_audits
SET started_at=now()-interval '26 hours',completed_at=now()-interval '25 hours' WHERE id=$1`, report.ID)
	stale := scrape()
	if deadline := stale.value(t, "source_audit_freshness_deadline_timestamp_seconds"); deadline >= float64(time.Now().Unix()) {
		t.Fatalf("elapsed source deadline should be stale: %v", deadline)
	}
	run(replacement, 1)
	if gaps := scrape().value(t, "source_audit_keys", "state", "gap"); gaps != 1 {
		t.Fatalf("unfinished follow-up should keep the last completed report: %v", gaps)
	}
	run(replacement, 1)
	clean := scrape()
	if clean.value(t, "source_audit_keys", "state", "gap") != 0 ||
		clean.value(t, "source_audit_keys", "state", "replicated") != keys ||
		clean.value(t, "source_audit_freshness_deadline_timestamp_seconds") <= float64(time.Now().Unix()) {
		t.Fatal("completed scheduled follow-up must clear verified gaps and refresh the deadline")
	}

	if err := store.ConfigureSourceAuditSchedule(ctx, policy.ID, 0); err != nil {
		t.Fatal(err)
	}
	run(replacement, 0)
	disabled := scrape()
	if disabled.value(t, "source_audit_schedule_enabled") != 0 ||
		disabled.value(t, "source_audit_freshness_deadline_timestamp_seconds") != 0 ||
		disabled.value(t, "source_audit_keys", "state", "replicated") != keys || disabled.value(t, "audit_schedule_enabled") != 1 {
		t.Fatal("disabling source scheduling should keep its reports and destination cadence")
	}
}

func TestScheduledSourceAuditUsesOnlyPostBackfillCompletions(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	runner := SourceAuditRunner{Store: store, Placement: placement}
	old := completedSourceReplayAudit(t, runner, policy.ID)
	backfill := BackfillRunner{Store: store, Placement: placement}
	if done, err := backfill.RunPage(ctx, policy.ID); err != nil || !done {
		t.Fatalf("backfill did not complete: %t, %v", done, err)
	}
	if err := store.ConfigureSourceAuditSchedule(ctx, policy.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if pages, err := runner.RunScheduled(ctx, policy.ID, 1); err != nil || pages != 1 {
		t.Fatalf("pre-backfill audit should not postpone the first scheduled source audit: %d, %v", pages, err)
	}
	report, err := store.SourceAuditReport(ctx, policy.ID, "", "")
	if err != nil || report.ID == old || report.CompletedAt == nil {
		t.Fatalf("first post-backfill scheduled report is missing: %+v, %v", report, err)
	}

	mustExec(t, pool, "UPDATE object_replication_backfills SET completed_at=now()-interval '2 days' WHERE policy_id=$1", policy.ID)
	mustExec(t, pool, `UPDATE object_replication_source_audits
SET started_at=now()-interval '3 hours',completed_at=now()-interval '2 hours' WHERE policy_id=$1`, policy.ID)
	manualID := completedSourceReplayAudit(t, runner, policy.ID)
	if pages, err := runner.RunScheduled(ctx, policy.ID, 1); err != nil || pages != 0 {
		t.Fatalf("post-backfill manual audit should satisfy the cadence: %d, %v", pages, err)
	}
	latest, err := store.SourceAuditReport(ctx, policy.ID, "", "")
	if err != nil || latest.ID != manualID {
		t.Fatalf("schedule should leave the recent manual audit as the latest report: %+v, %v", latest, err)
	}
}
