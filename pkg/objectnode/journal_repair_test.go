package objectnode

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func exportJournalRepairFinding(t *testing.T, primary *Store, digest string) (ScrubFindingView, string) {
	t.Helper()
	if _, err := primary.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	finishTestScrub(t, primary, 1024)
	findings, err := primary.ScrubFindings(t.Context(), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings.Items {
		if finding.Target.Kind == scrubJournalBlob && finding.Target.SHA256 == digest {
			return finding, writeRepairFindingExport(t, finding)
		}
	}
	t.Fatal("missing journal scrub finding", findings)
	return ScrubFindingView{}, ""
}

func TestJournalRepairRestoresCatchUpAfterMissingPayload(t *testing.T) {
	initial, donor := replicationPair(t)
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seed, lagging := filepath.Join(dir, "seed"), filepath.Join(dir, "lagging")
	if _, err := Backup(t.Context(), initial.root, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := BootstrapReplica(t.Context(), seed, lagging); err != nil {
		t.Fatal(err)
	}
	primary, err := Open(initial.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = primary.Close() })

	const body = "repairable payload"
	object := putText(t, primary, "later", body)
	donorProgress := catchUpTestReplica(t, primary, donor)
	primaryHead, err := primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	payload := primary.replicationPath("blobs/" + object.SHA256 + ".data")
	recordPath := primary.replicationPath("log/" + journalName(primaryHead.AppliedSequence))
	statePath := primary.replicationPath("state.json")
	recordBefore := readScrubRepairTestFile(t, recordPath)
	stateBefore := readScrubRepairTestFile(t, statePath)
	if err := os.Remove(payload); err != nil {
		t.Fatal(err)
	}
	finding, findingFile := exportJournalRepairFinding(t, primary, object.SHA256)
	if finding.Reason != "missing_blob" {
		t.Fatal(finding)
	}

	bundleDir := filepath.Join(dir, "bundle")
	if _, err := PrepareJournalRepair(t.Context(), lagging, findingFile, bundleDir); !errors.Is(err, ErrPrecondition) {
		t.Fatal("unapplied replica offered a source", err)
	}
	donorPayload := filepath.Join(donor, "replication", "blobs", object.SHA256+".data")
	badBytes := bytes.Repeat([]byte("X"), len(body))
	if err := os.WriteFile(donorPayload, badBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareJournalRepair(t.Context(), donor, findingFile, bundleDir); !errors.Is(err, ErrDigest) {
		t.Fatal("corrupt donor prepared a bundle", err)
	}
	if err := os.WriteFile(donorPayload, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	bundle, err := PrepareJournalRepair(t.Context(), donor, findingFile, bundleDir)
	if err != nil || bundle.Target != finding.Target || bundle.FindingID != finding.ID ||
		bundle.Replica.NodeID != donorProgress.Local.NodeID || bundle.Replica.AppliedHash != donorProgress.Local.AppliedHash ||
		bundle.Replica.AppliedSequence != donorProgress.Local.AppliedSequence {
		t.Fatal(bundle, err)
	}
	if _, err := JournalRepairFromBundle(t.Context(), primary.root, bundleDir, true); err == nil {
		t.Fatal("repair acquired the running primary")
	}
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	if node, err := Open(primary.root); !errors.Is(err, ErrCorrupt) {
		if node != nil {
			_ = node.Close()
		}
		t.Fatal("fixture should fail normal startup with a missing payload", err)
	}
	if err := os.Rename(donor, donor+"-offline"); err != nil {
		t.Fatal(err)
	}

	bundleBlob := filepath.Join(bundleDir, journalRepairBundleBlob)
	if err := os.WriteFile(bundleBlob, badBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := JournalRepairFromBundle(t.Context(), primary.root, bundleDir, true); !errors.Is(err, ErrDigest) {
		t.Fatal("repair accepted damaged bundle bytes", err)
	}
	if err := os.WriteFile(bundleBlob, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath, append(bytes.Clone(recordBefore), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := JournalRepairFromBundle(t.Context(), primary.root, bundleDir, true); !errors.Is(err, ErrCorrupt) {
		t.Fatal("repair proceeded with a damaged journal record", err)
	}
	if err := os.WriteFile(recordPath, recordBefore, 0600); err != nil {
		t.Fatal(err)
	}
	report, err := JournalRepairFromBundle(t.Context(), primary.root, bundleDir, false)
	if err != nil || report.Status != "ready" || report.JournalRepairBundle != bundle {
		t.Fatal(report, err)
	}
	if _, err := os.Lstat(payload); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview or a failed apply published bytes", err)
	}
	report, err = JournalRepairFromBundle(t.Context(), primary.root, bundleDir, true)
	if err != nil || report.Status != "repaired" || string(readScrubRepairTestFile(t, payload)) != body {
		t.Fatal(report, err)
	}
	report, err = JournalRepairFromBundle(t.Context(), primary.root, bundleDir, true)
	if err != nil || report.Status != "already_healthy" {
		t.Fatal("repair retry should recognize verified bytes", report, err)
	}
	if !bytes.Equal(stateBefore, readScrubRepairTestFile(t, statePath)) ||
		!bytes.Equal(recordBefore, readScrubRepairTestFile(t, recordPath)) {
		t.Fatal("repair rewrote the journal record or replication cursor")
	}
	raw := &Store{root: primary.root}
	verified, err := raw.readScrubFinding(finding.ID)
	if err != nil || verified.State != "verified" || verified.Reason != finding.Reason || verified.LastVerifiedAt.IsZero() {
		t.Fatal(verified, err)
	}

	restarted, err := Open(primary.root)
	if err != nil {
		t.Fatalf("start repaired primary: %v", err)
	}
	defer func() { _ = restarted.Close() }()
	progress := catchUpTestReplica(t, restarted, lagging)
	if progress.Local.AppliedSequence != primaryHead.AppliedSequence || progress.Local.AppliedHash != primaryHead.AppliedHash ||
		followerText(t, &Store{root: lagging}, "later") != body {
		t.Fatal("lagging follower did not replay the repaired payload", progress)
	}
}

func TestJournalRepairRejectsRetiredPayload(t *testing.T) {
	primary, donor := replicationPair(t)
	object := putText(t, primary, "later", "original")
	catchUpTestReplica(t, primary, donor)
	path := primary.replicationPath("blobs/" + object.SHA256 + ".data")
	if err := os.WriteFile(path, []byte("damaged!"), 0600); err != nil {
		t.Fatal(err)
	}
	_, finding := exportJournalRepairFinding(t, primary, object.SHA256)
	bundle := filepath.Join(t.TempDir(), "bundle")
	if _, err := PrepareJournalRepair(t.Context(), donor, finding, bundle); err != nil {
		t.Fatal(err)
	}
	drainOnline(t, primary, onlineOptions())
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := JournalRepairFromBundle(t.Context(), primary.root, bundle, true); !errors.Is(err, ErrPrecondition) {
		t.Fatal("repair accepted a retired payload", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repair recreated pruned bytes", err)
	}
}
