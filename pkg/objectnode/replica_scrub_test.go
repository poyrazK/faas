package objectnode

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestReplicaScrubDetectsDamageAfterCatchUp(t *testing.T) {
	primary, follower := replicationPair(t)
	object := putText(t, primary, "key", "original")
	progress := catchUpTestReplica(t, primary, follower)
	copy := &Store{root: follower}
	statePath := copy.replicationPath("state.json")
	before := readScrubRepairTestFile(t, statePath)
	for _, path := range []string{
		filepath.Join(copy.objectPath("test-bucket", "key"), object.ID+".data"),
		copy.replicationPath("blobs/" + object.SHA256 + ".data"),
	} {
		if err := os.WriteFile(path, []byte("damaged!"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	idle, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{StatusOnly: true})
	if err != nil || idle.Status.State != "idle" || idle.Current.NodeID != progress.Local.NodeID {
		t.Fatal(idle, err)
	}
	if _, err := os.Lstat(follower + ".replica-scrub"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status created evidence storage", err)
	}
	report, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 1024})
	if err != nil || report.Status.State != "complete" || report.Status.Failures != 2 || report.Status.Verified != 1 ||
		report.Status.Replica == nil || *report.Status.Replica != report.Current || !report.Status.LastVerifiedAt.IsZero() {
		t.Fatal(report, err)
	}

	page, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{Findings: true, MaxFindings: 1})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 1 || page.Findings.NextCursor == "" {
		t.Fatal(page, err)
	}
	nextPage, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{Findings: true, MaxFindings: 1, Cursor: page.Findings.NextCursor})
	if err != nil || nextPage.Findings == nil || len(nextPage.Findings.Items) != 1 || nextPage.Findings.NextCursor != "" {
		t.Fatal(nextPage, err)
	}
	first, second := page.Findings.Items[0], nextPage.Findings.Items[0]
	if first.Target.Kind == second.Target.Kind {
		t.Fatal("expected both live-object and retained-journal findings", first, second)
	}
	for _, finding := range []ScrubFindingView{first, second} {
		if finding.Target.SHA256 != object.SHA256 || finding.Reason != "checksum_mismatch" ||
			!finding.Current || !finding.CurrentKnown || finding.Replica == nil || *finding.Replica != report.Current {
			t.Fatal(finding)
		}
	}
	if !bytes.Equal(before, readScrubRepairTestFile(t, statePath)) {
		t.Fatal("scrub wrote the replication cursor")
	}
}

func TestReplicaScrubResumesAcrossStepsCatchUpAndPruning(t *testing.T) {
	primary, follower := replicationPair(t)
	body := strings.Repeat("a", 4096)
	object := putText(t, primary, "large", body)
	proof := catchUpTestReplica(t, primary, follower).Local
	first, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 260})
	if err != nil || first.Status.State != "running" || first.Status.CurrentBlobID != object.ID ||
		first.Status.CurrentOffset <= 0 || first.Status.Replica == nil {
		t.Fatal(first, err)
	}
	second, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 128})
	if err != nil || second.Status.RunID != first.Status.RunID ||
		second.Status.CurrentOffset != first.Status.CurrentOffset+128 ||
		second.Status.BytesRead != first.Status.BytesRead+128 {
		t.Fatal("partial hash was not reused on reopen", second, err)
	}
	if _, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{NewScan: true, MaxBytes: 128}); !errors.Is(err, ErrScrubBusy) {
		t.Fatal("replaced an unfinished worklist", err)
	}
	putText(t, primary, "large", strings.Repeat("b", 4096))
	putText(t, primary, "extra", "new")
	caughtUp := catchUpTestReplica(t, primary, follower).Local
	compactor, err := OpenFollower(follower)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = compactor.Close() })
	drainOnline(t, compactor.store, onlineOptions())
	if err := compactor.Close(); err != nil {
		t.Fatal(err)
	}
	report, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 1024})
	if err != nil || report.Status.Replica == nil || report.Status.Replica.AppliedSequence != proof.AppliedSequence ||
		report.Status.Replica.AppliedHash != proof.AppliedHash || report.Current.AppliedSequence != caughtUp.AppliedSequence ||
		report.Current.AppliedHash != caughtUp.AppliedHash || report.Status.RunID != first.Status.RunID ||
		report.Status.State != "complete" || report.Status.Stale != 2 || report.Status.Verified != 1 ||
		report.Status.Failures != 0 || !report.Status.LastVerifiedAt.IsZero() {
		t.Fatal("replaced object and pruned payload should be stale", report, err)
	}

	fresh, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{NewScan: true, MaxBytes: 8192})
	if err != nil || fresh.Status.RunID == report.Status.RunID || fresh.Status.State != "complete" ||
		fresh.Status.Targets != 3 || fresh.Status.Verified != 3 || fresh.Status.LastVerifiedAt.IsZero() ||
		fresh.Status.Replica == nil || *fresh.Status.Replica != fresh.Current {
		t.Fatal("fresh scan should cover the new applied catalog", fresh, err)
	}
}

func TestReplicaScrubUsesLocalStateInsteadOfSeedEvidence(t *testing.T) {
	primary, _ := replicationPair(t)
	inherited, err := primary.StartScrub(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	backup, follower, second := filepath.Join(dir, "backup"), filepath.Join(dir, "follower"), filepath.Join(dir, "second")
	if _, err := Backup(t.Context(), primary.root, backup); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{follower, second} {
		if _, err := BootstrapReplica(t.Context(), backup, path); err != nil {
			t.Fatal(err)
		}
	}
	seedState := filepath.Join(follower, "scrub", "progress.json")
	before := readScrubRepairTestFile(t, seedState)
	report, err := ReplicaScrub(t.Context(), follower, ReplicaScrubOptions{MaxBytes: 1024})
	if err != nil || report.Status.RunID == inherited.RunID || report.Status.Targets != 1 ||
		report.Status.State != "complete" || report.Status.Replica == nil {
		t.Fatal(report, err)
	}
	if !bytes.Equal(before, readScrubRepairTestFile(t, seedState)) {
		t.Fatal("replica scrub changed the primary's seeded evidence")
	}
	_, err = ReplicaScrub(t.Context(), second, ReplicaScrubOptions{StateDir: follower + ".replica-scrub", StatusOnly: true})
	if !errors.Is(err, ErrCorrupt) {
		t.Fatal("a different follower accepted the first follower's evidence", err)
	}
}

func TestReplicaScrubberKeepsLastVerifiedPositionAcrossFailedScan(t *testing.T) {
	primary, directory := replicationPair(t)
	putText(t, primary, "clean", "clean")
	catchUpTestReplica(t, primary, directory)
	clean, err := ReplicaScrub(t.Context(), directory, ReplicaScrubOptions{MaxBytes: 1024})
	if err != nil || clean.Status.State != "complete" || clean.Status.Failures != 0 {
		t.Fatal(clean, err)
	}

	// Exercise a checkpoint written before last_verified_position existed.
	evidence := &Store{scrubRoot: directory + ".replica-scrub", scrubPersist: writeJSON}
	var checkpoint scrubState
	if err := readJSON(evidence.scrubPath("progress.json"), &checkpoint); err != nil {
		t.Fatal(err)
	}
	verifiedAt := time.Now().UTC().Add(-2 * api.ObjectNodeScrubInterval)
	checkpoint.StartedAt = verifiedAt.Add(-time.Minute)
	checkpoint.CompletedAt, checkpoint.LastCompletedAt, checkpoint.LastVerifiedAt = verifiedAt, verifiedAt, verifiedAt
	checkpoint.LastVerifiedPosition = nil
	if err := evidence.saveScrubState(&checkpoint); err != nil {
		t.Fatal(err)
	}

	damage := putText(t, primary, "damaged", "good")
	catchUpTestReplica(t, primary, directory)
	copy := &Store{root: directory}
	if err := os.WriteFile(filepath.Join(copy.objectPath("test-bucket", "damaged"), damage.ID+".data"), []byte("bad!"), 0o600); err != nil {
		t.Fatal(err)
	}
	follower, err := OpenFollower(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = follower.Close() }()
	scrubber, err := follower.OpenScrubber("")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scrubber.Close() }()
	failed, err := scrubber.Step(t.Context(), 1024)
	if err != nil || failed.Status.RunID == clean.Status.RunID || failed.Status.State != "complete" ||
		failed.Status.Failures != 1 || failed.Status.Replica == nil || *failed.Status.Replica != failed.Current ||
		failed.Current.AppliedSequence <= clean.Current.AppliedSequence || !failed.Status.LastVerifiedAt.Equal(verifiedAt) ||
		failed.Status.LastVerifiedPosition == nil || *failed.Status.LastVerifiedPosition != clean.Current {
		t.Fatal("failed scan displaced earlier verification", failed, err)
	}
}
