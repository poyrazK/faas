package objectnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMixedScrubRepairResumesAfterJournalPublication(t *testing.T) {
	primary, follower := replicationPair(t)
	const objectBody, journalBody = "catalog payload", "retained replay bytes"
	object := putText(t, primary, "object", objectBody)
	journalObject := putText(t, primary, "journal-source", journalBody)
	position := catchUpTestReplica(t, primary, follower).Local
	objectPath := strings.Replace(scrubObjectPath(t, primary, object.Key), primary.root, follower, 1)
	journalPath := filepath.Join(follower, "replication", "blobs", journalObject.SHA256+".data")
	if err := os.WriteFile(objectPath, []byte(strings.Repeat("x", len(objectBody))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(journalPath); err != nil {
		t.Fatal(err)
	}
	if report, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 4096}); err != nil ||
		report.Status.State != "complete" || report.Status.Failures != 2 {
		t.Fatal(report, err)
	}
	page, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 2 {
		t.Fatal(page, err)
	}
	var journalEntry, objectEntry ScrubRepairBatchEntry
	for _, finding := range page.Findings.Items {
		entry := ScrubRepairBatchEntry{FindingID: finding.ID, Target: finding.Target}
		switch finding.Target.Kind {
		case scrubJournalBlob:
			journalEntry = entry
		case "object":
			objectEntry = entry
		}
	}
	head, err := primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	source := localReplicationSource{primary}
	proofs, err := findPrimaryJournalRepairReferences(t.Context(), source, head, []ScrubTarget{journalEntry.Target})
	if err != nil {
		t.Fatal(err)
	}
	proof := proofs[journalObject.SHA256]
	journalEntry.JournalReference = &proof
	bundle := ScrubRepairBatch{
		Version: scrubRepairMixedBatchVersion, FollowerID: position.NodeID, JournalBaseSequence: head.BaseSequence,
		Primary: &ScrubRepairPrimarySource{ScrubRepairReplicaSource: replicaScrubPosition(primary.replication), Epoch: head.Epoch},
		Entries: []ScrubRepairBatchEntry{journalEntry, objectEntry}, Bytes: int64(len(journalBody) + len(objectBody)),
	}
	bundleDir := filepath.Join(t.TempDir(), "mixed-bundle")
	if _, err := publishScrubRepairBatch(t.Context(), bundleDir, bundle, func(stage string) error {
		if err := os.WriteFile(filepath.Join(stage, journalEntry.FindingID+".data"), []byte(journalBody), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(stage, objectEntry.FindingID+".data"), []byte(objectBody), 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scrubStateDir := ""
	report, err := scrubRepairBatchFromBundle(ctx, follower, bundleDir, &scrubStateDir, true, func(phase string) error {
		if phase == "published" {
			cancel()
		}
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || report.Passed || len(report.Entries) != 2 ||
		report.Entries[0].Status != "failed" || report.Entries[1].Status != "not_processed" {
		t.Fatal(report, err)
	}
	if string(readScrubRepairTestFile(t, journalPath)) != journalBody ||
		string(readScrubRepairTestFile(t, objectPath)) != strings.Repeat("x", len(objectBody)) {
		t.Fatal("expected the journal rename to survive interruption")
	}
	report, err = ReplicaScrubRepairBatchFromBundle(t.Context(), follower, bundleDir, "", true)
	if err != nil || !report.Passed || len(report.Entries) != 2 || report.Entries[0].Status != "already_healthy" || report.Entries[1].Status != "repaired" {
		t.Fatal(report, err)
	}
	preflight, err := ReplicaPreflightWithOptions(t.Context(), follower, source, ReplicaPreflightOptions{VerifyData: true})
	if err != nil || preflight.Verification == nil || preflight.Verification.State != "verified" {
		t.Fatal(preflight, err)
	}
}
