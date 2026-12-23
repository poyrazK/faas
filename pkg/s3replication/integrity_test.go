package s3replication

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type unreadableIntegrityReplica struct{ objectClient }

func (unreadableIntegrityReplica) SignBucketObject(context.Context, string, string, api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	return api.ObjectSignedRequest{}, errors.New("replica read temporarily unavailable")
}

func TestReplicaIntegrityFollowsTheVerifiedReplacement(t *testing.T) {
	store, f, placement, req, damaged := prepareCorruptionRepair(t)
	ctx := t.Context()
	// Findings created before deployment use the scrub start as their timestamp.
	mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET observed_at=NULL WHERE scrub_id=$1", req.ScrubID)
	original, err := store.ScrubReport(ctx, req.PolicyID, req.ScrubID, "")
	if err != nil {
		t.Fatal(err)
	}
	read := func(want string) IntegrityFinding {
		t.Helper()
		report, err := store.ReplicaIntegrityReport(ctx, req.PolicyID, "")
		if err != nil || report.OpenFindings != 1 || len(report.Findings) != 1 || report.OldestOpenAt == nil ||
			!report.OldestOpenAt.Equal(original.StartedAt) || report.Findings[0].TargetVersionID != damaged.ID ||
			report.Findings[0].Key != req.Key || report.Findings[0].State != want {
			t.Fatalf("unexpected open integrity finding: %+v, %v", report, err)
		}
		return report.Findings[0]
	}
	scrub := func(p APIPlacement, wantCode string) string {
		t.Helper()
		runner := ScrubRunner{Store: store, Placement: p}
		id, err := runner.Start(ctx, req.PolicyID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runner.RunBatch(ctx, req.PolicyID, id, DefaultScrubReadBudget); err != nil {
			t.Fatal(err)
		}
		report, err := store.ScrubReport(ctx, req.PolicyID, id, "")
		if err != nil || len(report.Findings) != 1 || report.Findings[0].Code != wantCode {
			t.Fatalf("unexpected scrub result: %+v, %v", report, err)
		}
		return id
	}
	first := read("awaiting_repair")
	scrub(placement, "checksum_mismatch")
	repeated := read("awaiting_repair")
	if !repeated.FirstDetectedAt.Equal(first.FirstDetectedAt) || !repeated.LastDetectedAt.After(first.LastDetectedAt) {
		t.Fatalf("repeat observation did not preserve age: before=%+v after=%+v", first, repeated)
	}
	unreadable := APIPlacement{Client: unreadableIntegrityReplica{placement.Client}}
	scrub(unreadable, "unverified")
	if stillOpen := read("awaiting_repair"); !stillOpen.LastDetectedAt.Equal(repeated.LastDetectedAt) {
		t.Fatalf("unverified read changed the recorded mismatch: %+v", stillOpen)
	}
	lastMismatchID := scrub(placement, "checksum_mismatch")

	repair, err := (RepairRunner{Store: store, Placement: placement}).PlanCorruption(ctx, req, true)
	if err != nil || repair.ID == "" || read("queued").RepairID != repair.ID {
		t.Fatalf("queueing did not preserve the finding: %+v, %v", repair, err)
	}
	mustExec(t, store.Pool, "UPDATE object_replication_repairs SET state='blocked',finished_at=now() WHERE id=$1", repair.ID)
	if blocked := read("blocked"); blocked.RepairID != repair.ID {
		t.Fatalf("blocked finding does not identify its repair: %+v", blocked)
	}
	if err := store.RetryRepair(ctx, req.PolicyID, repair.ID); err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, req.PolicyID)

	after, err := store.ReplicaIntegrityReport(ctx, req.PolicyID, "")
	if err != nil || after.OpenFindings != 0 || len(after.Findings) != 0 || len(after.RecentRepaired) != 1 {
		t.Fatalf("verified repair did not clear the open finding: %+v, %v", after, err)
	}
	repaired := after.RecentRepaired[0]
	if repaired.TargetVersionID != damaged.ID || repaired.RepairID != repair.ID || repaired.ReplacementVersionID == damaged.ID ||
		!immutableID(repaired.ReplacementVersionID) || repaired.RepairedAt == nil || !repaired.FirstDetectedAt.Equal(original.StartedAt) {
		t.Fatalf("repair evidence was not linked to the exact damaged version: %+v", repaired)
	}
	metrics := scrapeReplication(t, NewMetricsHandler(store), f.policy)
	if metrics.value(t, "integrity_open_findings") != 0 || metrics.value(t, "integrity_oldest_open_timestamp_seconds") != 0 ||
		metrics.value(t, "scrub_confirmed_mismatches") != 1 {
		t.Fatal("current integrity metrics did not clear independently of historical scrub counts")
	}
	history, err := store.ScrubReport(ctx, req.PolicyID, lastMismatchID, "")
	if err != nil || history.Mismatches != 1 || len(history.Findings) != 1 {
		t.Fatalf("repair changed scrub history: %+v, %v", history, err)
	}
	status, err := store.Status(ctx, req.PolicyID)
	if err != nil || status.Integrity == nil || status.Integrity.OpenFindings != 0 {
		t.Fatalf("status did not reflect the resolved finding: %+v, %v", status.Integrity, err)
	}

	f.mu.Lock()
	current := &f.buckets[f.policy.TargetBucket][req.Key][1]
	current.data[0] ^= 1
	f.mu.Unlock()
	scrub(placement, "checksum_mismatch")
	newDamage, err := store.ReplicaIntegrityReport(ctx, req.PolicyID, "")
	if err != nil || newDamage.OpenFindings != 1 || len(newDamage.Findings) != 1 ||
		newDamage.Findings[0].TargetVersionID != repaired.ReplacementVersionID ||
		newDamage.Findings[0].RepairID != "" || newDamage.Findings[0].State != "awaiting_repair" {
		t.Fatalf("the earlier repair masked damage to its replacement: %+v, %v", newDamage, err)
	}
}
