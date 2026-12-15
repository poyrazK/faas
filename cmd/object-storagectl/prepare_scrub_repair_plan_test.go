package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestPrepareScrubRepairPlanResumesCompletedGroups(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	peer := filepath.Join(f.dir, "different-donor")
	if _, err := objectnode.BootstrapReplica(t.Context(), f.seed, peer); err != nil {
		t.Fatal(err)
	}
	const bucket = "test-bucket"
	put := func(key string) objectnode.Object {
		t.Helper()
		o, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	object, journal := put("object"), put("journal")
	through, err := f.primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	unresolved := put("unresolved")
	position := f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	f.catchUp(t, peer)
	compaction := objectnode.DefaultCompactionOptions()
	compaction.TriggerRecords, compaction.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), compaction); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.primary.ReplicationStatus()
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal(head, err)
	}
	journalPath := func(root string, o objectnode.Object) string {
		return filepath.Join(root, "replication", "blobs", o.SHA256+".data")
	}
	objectPath := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
		"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(object.Key))), object.ID+".data")
	for _, path := range []string{objectPath, journalPath(f.follower, journal), journalPath(f.follower, unresolved), journalPath(f.donor, unresolved)} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 3 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 3 {
		t.Fatal(page, err)
	}
	input, planDir, outputDir := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "plan"), filepath.Join(f.dir, "prepared")
	body, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, body, 0o600); err != nil {
		t.Fatal(err)
	}
	var requests, transfers atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get(objectnode.ReplicationQuery) == objectnode.ReplicationRepairObjects {
			transfers.Add(1)
		}
		f.handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--source", server.URL, "--replica-dir", f.donor,
		"--findings-file", input, "--plan-dir", planDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	prepare := []string{"prepare-scrub-repair-plan", "--plan-dir", planDir, "--output-dir", outputDir}
	primaryFindings := filepath.Join(planDir, "primary.json")
	original, err := os.ReadFile(primaryFindings)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := os.ReadFile(filepath.Join(planDir, "donor-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(primaryFindings, wrong, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), prepare, io.Discard); !errors.Is(err, objectnode.ErrCorrupt) {
		t.Fatal("accepted a different findings export", err)
	}
	if _, err := os.Lstat(outputDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid plan created output", err)
	}
	if err := os.WriteFile(primaryFindings, original, 0o600); err != nil {
		t.Fatal(err)
	}

	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	runPreparation := func(args []string, primaryStatus, donorStatus string) objectnode.ScrubRepairPlanPreparationReport {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), args, &out)
		wantPass := primaryStatus != "failed" && donorStatus != "failed"
		var report objectnode.ScrubRepairPlanPreparationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || (err == nil) != wantPass ||
			report.Passed != wantPass || report.FollowerID != position.NodeID || len(report.Groups) != 2 ||
			len(report.Unresolved) != 1 || report.Unresolved[0].Target.SHA256 != unresolved.SHA256 {
			t.Fatal(out.String(), err, decodeErr)
		}
		if report.Groups[0].Source != "primary" || report.Groups[0].Status != primaryStatus ||
			report.Groups[1].Source != "donor-1" || report.Groups[1].Status != donorStatus {
			t.Fatal(out.String())
		}
		return report
	}
	applicationArgs := []string{"replica-scrub-repair-plan", "--plan-dir", planDir, "--output-dir", outputDir}
	runApplication := func(apply bool, primaryStatus, donorStatus string) {
		t.Helper()
		args := append(append([]string{}, applicationArgs...), "--data-dir", f.follower)
		if apply {
			args = append(args, "--apply")
		}
		var out bytes.Buffer
		err := run(t.Context(), args, &out)
		var report objectnode.ScrubRepairPlanApplicationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || err == nil || report.Passed ||
			report.Apply != apply || report.Destination.NodeID != position.NodeID || len(report.Entries) != len(page.Findings.Items) {
			t.Fatal(out.String(), err, decodeErr)
		}
		want := map[string]string{object.ID: primaryStatus, journal.SHA256: donorStatus, unresolved.SHA256: "unresolved"}
		for i, entry := range report.Entries {
			if entry.FindingID != page.Findings.Items[i].ID || entry.Status != want[entry.Target.BlobID] {
				t.Fatal(out.String(), want)
			}
		}
	}
	offline := filepath.Join(f.dir, "offline-donor")
	rename(f.donor, offline)
	first := runPreparation(append(prepare, "--source", server.URL), "prepared", "failed")
	if first.Groups[0].Bundle == "" || first.Groups[1].Bundle != "" || transfers.Load() == 0 {
		t.Fatal(first, transfers.Load())
	}
	if _, err := os.Lstat(filepath.Join(outputDir, "donor-1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unavailable donor published a bundle", err)
	}
	wrongFollower := append(append([]string{}, applicationArgs...), "--data-dir", peer,
		"--state-dir", f.follower+".replica-scrub", "--apply")
	if err := run(t.Context(), wrongFollower, io.Discard); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("accepted another follower in the stream", err)
	}
	runApplication(false, "ready", "not_prepared")
	if _, err := os.Lstat(objectPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview changed the missing object", err)
	}
	runApplication(true, "repaired", "not_prepared")
	before := requests.Load()
	rename(peer, f.donor)
	rejected := runPreparation(prepare, "already_prepared", "failed")
	if !strings.Contains(rejected.Groups[1].Error, objectnode.ErrReplicationFork.Error()) {
		t.Fatal("accepted replacement donor", rejected)
	}
	rename(f.donor, peer)
	rename(offline, f.donor)
	second := runPreparation(prepare, "already_prepared", "prepared")
	if second.Groups[0].Bundle != first.Groups[0].Bundle || requests.Load() != before {
		t.Fatal("retry accessed the primary", second, requests.Load(), before)
	}
	runPreparation(prepare, "already_prepared", "already_prepared")
	for _, finding := range page.Findings.Items {
		if finding.Target.BlobID != journal.SHA256 {
			continue
		}
		path := filepath.Join(second.Groups[1].Bundle, finding.ID+".data")
		if err := os.WriteFile(path, []byte(strings.Repeat("x", int(journal.Size))), 0o600); err != nil {
			t.Fatal(err)
		}
		runApplication(true, "already_healthy", "failed")
		if _, err := os.Lstat(journalPath(f.follower, journal)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published a corrupt journal payload", err)
		}
		if err := os.WriteFile(path, []byte(journal.Key), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runApplication(true, "already_healthy", "repaired")
	runApplication(true, "already_healthy", "already_healthy")
	for path, want := range map[string]string{objectPath: object.Key, journalPath(f.follower, journal): journal.Key} {
		if actual, err := os.ReadFile(path); err != nil || string(actual) != want {
			t.Fatal(path, string(actual), err)
		}
	}
	if _, err := os.Lstat(journalPath(f.follower, unresolved)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unresolved payload was modified", err)
	}
	for _, finding := range page.Findings.Items {
		if finding.Target.BlobID == object.ID {
			if err := os.WriteFile(filepath.Join(first.Groups[0].Bundle, finding.ID+".data"),
				[]byte(strings.Repeat("x", int(object.Size))), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	corrupt := runPreparation(prepare, "failed", "already_prepared")
	if corrupt.Groups[0].Bundle != "" || requests.Load() != before {
		t.Fatal("corrupt completed bundle was reused or redownloaded", corrupt, requests.Load(), before)
	}

	if result, err := objectnode.CompactJournal(t.Context(), f.follower, through.AppliedSequence); err != nil || result.RecordsPruned == 0 {
		t.Fatal("expected the first journal finding to be pruned", result, err)
	}
	put("after-plan")
	current := f.catchUp(t, f.follower)
	f.catchUp(t, peer)
	if current.AppliedSequence <= position.AppliedSequence {
		t.Fatal("expected the paused follower position to advance", current)
	}
	if err := os.WriteFile(journalPath(f.follower, unresolved), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	remaining := filepath.Join(f.dir, "remaining.json")
	exportArgs := append(append([]string{}, applicationArgs...), "--data-dir", f.follower, "--apply", "--remaining-findings")
	if err := run(t.Context(), append(exportArgs, filepath.Join(outputDir, "remaining.json")), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("allowed remaining findings inside the bundle directory", err)
	}
	var exported bytes.Buffer
	err = run(t.Context(), append(exportArgs, remaining), &exported)
	var application objectnode.ScrubRepairPlanApplicationReport
	if decodeErr := json.Unmarshal(exported.Bytes(), &application); decodeErr != nil || err == nil || application.Passed ||
		application.RemainingFindings == nil || application.RemainingFindings.Count != 1 ||
		application.RemainingFindings.Bytes != unresolved.Size || application.Destination.AppliedHash != current.AppliedHash {
		t.Fatal(exported.String(), err, decodeErr)
	}
	wantRemainder := map[string]string{object.ID: "healthy", journal.SHA256: "superseded", unresolved.SHA256: "damaged"}
	for _, entry := range application.Entries {
		if entry.RemainingStatus != wantRemainder[entry.Target.BlobID] {
			t.Fatal(entry, wantRemainder)
		}
	}
	body, err = os.ReadFile(remaining)
	if err != nil {
		t.Fatal(err)
	}
	var remainder []objectnode.ScrubFindingView
	if err := json.Unmarshal(body, &remainder); err != nil || len(remainder) != 1 ||
		remainder[0].Target.SHA256 != unresolved.SHA256 || remainder[0].Reason != "size_mismatch" ||
		remainder[0].Replica == nil || remainder[0].Replica.AppliedHash != current.AppliedHash {
		t.Fatal(string(body), err)
	}
	exported.Reset()
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", peer, "--findings-file", remaining}, &exported); err != nil {
		t.Fatal(err)
	}
	var next objectnode.ScrubRepairPlan
	if err := json.Unmarshal(exported.Bytes(), &next); err != nil || next.AvailableCount != 1 || len(next.Entries) != 1 ||
		next.Entries[0].FindingID != remainder[0].ID {
		t.Fatal(exported.String(), err)
	}
}
