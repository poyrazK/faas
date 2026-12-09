package objectnode

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrepareScrubRepairBatchFromReplica(t *testing.T) {
	primary, follower := replicationPair(t)
	const body = "after the backup"
	blobs := make(map[string]string)
	for _, key := range []string{"later-one", "later-two"} {
		putText(t, primary, key, body)
		blobs[key] = scrubObjectPath(t, primary, key)
		if err := os.WriteFile(blobs[key], []byte("corrupted bytes!"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := primary.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := finishTestScrub(t, primary, 1024); status.Failures != 2 {
		t.Fatal(status)
	}
	findings, err := primary.ScrubFindings(t.Context(), "", 10)
	if err != nil || len(findings.Items) != 2 {
		t.Fatal(findings, err)
	}
	export := exportTestRepairBatchFindings(t, findings.Items)
	bundle := filepath.Join(t.TempDir(), "batch")
	limits := ScrubRepairBatchLimits{MaxObjects: 2, MaxBytes: 2 * int64(len(body))}
	prepare := func() (ScrubRepairBatch, error) {
		return PrepareScrubRepairBatchFromReplica(t.Context(), follower, export, bundle, limits)
	}
	reject := func(want error) {
		t.Helper()
		if result, err := prepare(); err == nil || (want != nil && !errors.Is(err, want)) {
			t.Fatal(result, err)
		}
		if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("failed preparation published a bundle", err)
		}
	}

	// A settled but lagging follower has neither of the selected blobs.
	reject(os.ErrNotExist)
	progress, err := CatchUpReplica(t.Context(), follower, localReplicationSource{primary}, CatchUpOptions{MaxEntries: 10, MaxBytes: 1})
	if err != nil || progress.CaughtUp || progress.Local.ReceivedSequence <= progress.Local.AppliedSequence {
		t.Fatal(progress, err)
	}
	reject(ErrCorrupt)

	progress = catchUpTestReplica(t, primary, follower)
	activeFollower, err := OpenFollower(follower)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = activeFollower.Close() })
	reject(nil)
	if err := activeFollower.Close(); err != nil {
		t.Fatal(err)
	}

	donor := &Store{root: follower}
	donorBlob, err := donor.scrubRepairBlobPath(findings.Items[1].Target, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(donorBlob, []byte("corrupted bytes!"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(ErrDigest)
	if err := os.WriteFile(donorBlob, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}

	info, err := prepare()
	source := progress.Local
	wantSource := ScrubRepairReplicaSource{
		StreamID: source.StreamID, NodeID: source.NodeID, AppliedSequence: source.AppliedSequence, AppliedHash: source.AppliedHash,
	}
	if err != nil || info.Version != scrubRepairReplicaBatchVersion || info.Replica == nil || *info.Replica != wantSource ||
		info.BackupID != "" || info.BackupManifestSHA256 != "" || info.Bytes != limits.MaxBytes || len(info.Entries) != 2 {
		t.Fatal(info, err)
	}
	if status, err := ReadReplicationStatus(follower); err != nil || status.Role != "follower" ||
		status.AppliedSequence != source.AppliedSequence || status.AppliedHash != source.AppliedHash {
		t.Fatal("preparation changed the donor role or position", status, err)
	}
	if err := os.Rename(follower, follower+"-offline"); err != nil {
		t.Fatal(err)
	}
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}

	differentPrimary, _ := replicationPair(t)
	if err := differentPrimary.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareScrubRepairBatchFromReplica(t.Context(), differentPrimary.root, export, bundle+"-primary", limits); !errors.Is(err, ErrInvalid) {
		t.Fatal("preparation accepted a primary as a follower", err)
	}
	if report, err := ScrubRepairBatchFromBundle(t.Context(), differentPrimary.root, bundle, true); !errors.Is(err, ErrReplicationFork) || report.Version != 0 {
		t.Fatal("repair accepted a different stream", report, err)
	}

	for _, apply := range []bool{false, true} {
		report, err := ScrubRepairBatchFromBundle(t.Context(), primary.root, bundle, apply)
		if err != nil || !report.Passed || report.Replica == nil || *report.Replica != wantSource || len(report.Entries) != 2 {
			t.Fatal(report, err)
		}
		status, wantBody := "ready", "corrupted bytes!"
		if apply {
			status, wantBody = "repaired", body
		}
		for _, result := range report.Entries {
			if result.Status != status || string(readScrubRepairTestFile(t, blobs[result.Target.Key])) != wantBody {
				t.Fatal(result)
			}
		}
	}
}
