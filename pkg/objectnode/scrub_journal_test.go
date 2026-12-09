package objectnode

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestScrubJournalDetectsReferencedDamageOnce(t *testing.T) {
	for _, tc := range []struct {
		name, payload, reason string
		journalBytes          int64
	}{
		{name: "same-size corruption", payload: "broken", reason: "checksum_mismatch", journalBytes: 6},
		{name: "missing blob", reason: "missing_blob"},
		{name: "shortened blob", payload: "short", reason: "size_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary, _ := replicationPair(t)
			object := putText(t, primary, "first", "shared")
			putText(t, primary, "second", "shared")
			path := primary.replicationPath("blobs/" + object.SHA256 + ".data")
			if tc.payload == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.payload), 0600); err != nil {
				t.Fatal(err)
			}
			status, err := primary.StartScrub(t.Context())
			if err != nil || status.Targets != 4 {
				t.Fatal("two journal references should add one target to the three objects", status, err)
			}
			status = finishTestScrub(t, primary, 1024)
			if status.Processed != 4 || status.Verified != 3 || status.Failures != 1 || status.Stale != 0 ||
				status.BytesRead != 16+tc.journalBytes || !status.LastVerifiedAt.IsZero() {
				t.Fatal(status)
			}
			replication, err := primary.ReplicationStatus()
			if err != nil {
				t.Fatal(err)
			}
			findings, err := primary.ScrubFindings(t.Context(), "", 10)
			if err != nil || len(findings.Items) != 1 {
				t.Fatal(findings, err)
			}
			finding := findings.Items[0]
			if finding.Target.Kind != scrubJournalBlob || finding.Target.StreamID != replication.StreamID ||
				finding.Target.BlobID != object.SHA256 || finding.Target.SHA256 != object.SHA256 ||
				finding.Target.Size != object.Size || finding.Reason != tc.reason || !finding.Current || !finding.CurrentKnown {
				t.Fatal(finding)
			}
			if readText(t, primary, "first") != "shared" || readText(t, primary, "second") != "shared" {
				t.Fatal("scrub changed live object contents")
			}
		})
	}
}

func TestScrubJournalResumesPartialHashAfterRestart(t *testing.T) {
	primary, _ := replicationPair(t)
	data := strings.Repeat("a", 4096)
	object := putText(t, primary, "large", data)
	if _, err := primary.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	liveBytes := object.Size + int64(len("seed"))
	status, err := primary.ScrubStep(t.Context(), liveBytes+129)
	if err != nil || status.State != "running" || status.Processed != 2 ||
		status.CurrentBlobID != object.SHA256 || status.CurrentOffset != 129 {
		t.Fatal(status, err)
	}
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(primary.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	resumed, err := reopened.ScrubStatus()
	if err != nil || resumed.RunID != status.RunID || resumed.CurrentOffset != 129 {
		t.Fatal(resumed, err)
	}
	resumed = finishTestScrub(t, reopened, 256)
	if resumed.RunID != status.RunID || resumed.Targets != 3 || resumed.Verified != 3 ||
		resumed.BytesRead != liveBytes+object.Size || resumed.LastVerifiedAt.IsZero() {
		t.Fatal("journal hash did not resume from the saved offset", resumed)
	}
}

func TestScrubJournalChecksReplayableReferencesDuringCompaction(t *testing.T) {
	for _, tc := range []struct {
		name       string
		references int
		stale      int64
	}{
		{name: "last reference retired", references: 1, stale: 1},
		{name: "later reference retained", references: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary, _ := replicationPair(t)
			object := putText(t, primary, "first", "shared")
			if tc.references == 2 {
				putText(t, primary, "second", "shared")
			}
			if _, err := primary.StartScrub(t.Context()); err != nil {
				t.Fatal(err)
			}
			budget := int64(len("seed")) + int64(tc.references)*object.Size + 1
			if status, err := primary.ScrubStep(t.Context(), budget); err != nil || status.CurrentOffset != 1 ||
				status.CurrentBlobID != object.SHA256 {
				t.Fatal(status, err)
			}

			interrupted := errors.New("compaction paused before unlink")
			primary.compactionCheckpoint = func(phase string) error {
				if phase == "after checkpoint" {
					return interrupted
				}
				return nil
			}
			if _, err := primary.CompactStep(t.Context(), onlineOptions()); !errors.Is(err, interrupted) {
				t.Fatal(err)
			}
			replication, err := primary.ReplicationStatus()
			if err != nil || replication.BaseSequence != 1 || replication.Checkpoint == nil || !replication.Checkpoint.Pruning {
				t.Fatal(replication, err)
			}
			if _, err := os.Stat(primary.replicationPath("blobs/" + object.SHA256 + ".data")); err != nil {
				t.Fatal("the physical blob should still exist before unlink", err)
			}
			status := finishTestScrub(t, primary, 1024)
			if status.Stale != tc.stale || status.Failures != 0 || status.Verified != status.Targets-tc.stale ||
				(status.LastVerifiedAt.IsZero() != (tc.stale != 0)) {
				t.Fatal(status)
			}
			primary.compactionCheckpoint = nil
			drainOnline(t, primary, onlineOptions())
		})
	}
}
