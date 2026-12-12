package objectnode

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestReplicaPreflightReportsLagAndScrubCoverage(t *testing.T) {
	primary, directory := replicationPair(t)
	source := localReplicationSource{primary}
	local := &Store{root: directory}
	scrubDir := filepath.Join(t.TempDir(), "scrub")
	check := func(reason, coverage string, lag int64) ReplicaPreflightReport {
		t.Helper()
		report, err := ReplicaPreflight(t.Context(), directory, scrubDir, source)
		if err != nil || report.Reason != reason || report.LagRecords == nil || *report.LagRecords != lag ||
			report.Scrub == nil || report.Scrub.Coverage != coverage {
			t.Fatalf("wanted %s, %s, lag %d, got %+v, scrub %+v, error %v", reason, coverage, lag, report, report.Scrub, err)
		}
		return report
	}
	putText(t, primary, "key", "payload")
	check("catch_up_required", "missing", 1)
	if _, err := os.Lstat(scrubDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight created a scrub checkpoint directory", err)
	}
	partial, err := CatchUpReplica(t.Context(), directory, source, CatchUpOptions{MaxEntries: 1, MaxBytes: 1})
	if err != nil || partial.CaughtUp || partial.Local.ReceivedSequence != 1 {
		t.Fatal(partial, err)
	}
	checkpoint := local.replicationPath("state.json")
	before := readScrubRepairTestFile(t, checkpoint)
	pending := check("catch_up_required", "missing", 1)
	if pending.PendingSequence == nil || *pending.PendingSequence != 1 || pending.Local.ReceivedSequence != *pending.PendingSequence ||
		!bytes.Equal(before, readScrubRepairTestFile(t, checkpoint)) {
		t.Fatal("preflight did not preserve the received-only checkpoint", pending)
	}
	catchUpTestReplica(t, primary, directory)
	scrub, err := ReplicaScrub(t.Context(), directory, ReplicaScrubOptions{MaxBytes: 1024, StateDir: scrubDir})
	if err != nil || scrub.Status.LastVerifiedPosition == nil {
		t.Fatal(scrub, err)
	}
	scrubCheckpoint := filepath.Join(scrubDir, "progress.json")
	before = readScrubRepairTestFile(t, scrubCheckpoint)
	caughtUp := check(ReplicaPreflightFenceRequired, "current_position", 0)
	if caughtUp.Scrub.Status == nil || caughtUp.Scrub.Status.LastVerifiedPosition == nil ||
		*caughtUp.Scrub.Status.LastVerifiedPosition != *scrub.Status.LastVerifiedPosition {
		t.Fatal("current scrub verification was omitted", caughtUp)
	}
	putText(t, primary, "new", "more")
	catchUpTestReplica(t, primary, directory)
	check(ReplicaPreflightFenceRequired, "older_position", 0)
	if !bytes.Equal(before, readScrubRepairTestFile(t, scrubCheckpoint)) {
		t.Fatal("preflight changed scrub evidence")
	}
	if err := os.WriteFile(scrubCheckpoint, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	unavailable := check(ReplicaPreflightFenceRequired, "unavailable", 0)
	if unavailable.Scrub.Error == "" || unavailable.Scrub.Status != nil {
		t.Fatal("invalid scrub evidence looked healthy", unavailable.Scrub)
	}
}

func TestReplicaPreflightObservesUncheckpointedEntry(t *testing.T) {
	primary, directory := replicationPair(t)
	putText(t, primary, "key", "payload")
	head, err := primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := primary.ReplicationEntry(head.StreamID, head.AppliedSequence)
	if err != nil {
		t.Fatal(err)
	}
	local := &Store{root: directory}
	if _, err := writeReplicationJSON(local.replicationPath("log/"+journalName(entry.Sequence)), entry); err != nil {
		t.Fatal(err)
	}
	checkpoint := local.replicationPath("state.json")
	state, err := local.readReplicationState()
	if err != nil {
		t.Fatal(err)
	}
	state.PrimaryID = ""
	if _, err := writeReplicationJSON(checkpoint, sealReplication(state)); err != nil {
		t.Fatal(err)
	}
	before := readScrubRepairTestFile(t, checkpoint)
	report, err := ReplicaPreflightWithOptions(t.Context(), directory, localReplicationSource{primary}, ReplicaPreflightOptions{VerifyData: true})
	if err != nil || report.Reason != "catch_up_required" || report.PendingSequence == nil ||
		*report.PendingSequence != entry.Sequence || report.Local.ReceivedSequence != 0 || report.Local.PrimaryID != "" ||
		report.Verification == nil || report.Verification.State != "skipped" ||
		!bytes.Equal(before, readScrubRepairTestFile(t, checkpoint)) {
		t.Fatal("preflight adopted a pending record or failed to report it", report, err)
	}
}

func TestReplicaPreflightRejectsUnavailableOrIncompatibleSource(t *testing.T) {
	t.Run("source unavailable", func(t *testing.T) {
		_, directory := replicationPair(t)
		report, err := ReplicaPreflight(t.Context(), directory, "", unavailablePromotionSource{})
		if !errors.Is(err, io.ErrUnexpectedEOF) || report.Reason != "source_unavailable" || report.LagRecords != nil || report.Local == nil {
			t.Fatal(report, err)
		}
	})
	t.Run("behind compacted floor", func(t *testing.T) {
		primary, directory := replicationPair(t)
		putText(t, primary, "key", "payload")
		drainOnline(t, primary, onlineOptions())
		report, err := ReplicaPreflight(t.Context(), directory, "", localReplicationSource{primary})
		if err != nil || report.Reason != "reseed_required" || report.Source == nil || report.Local == nil || report.Source.BaseSequence <= report.Local.AppliedSequence {
			t.Fatal(report, err)
		}
	})
	t.Run("handoff for another follower", func(t *testing.T) {
		primary, directory := replicationPair(t)
		request := fenceTestRequest(t, primary, directory)
		request.TargetID = uuid.NewString()
		grant, err := primary.FencePrimary(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		report, err := ReplicaPreflight(t.Context(), directory, "", localReplicationSource{primary})
		if err != nil || report.Reason != "handoff_target_mismatch" || report.Source == nil || report.Source.Handoff == nil ||
			*report.Source.Handoff != grant || report.Local.Role != "follower" {
			t.Fatal(report, err)
		}
	})
}
