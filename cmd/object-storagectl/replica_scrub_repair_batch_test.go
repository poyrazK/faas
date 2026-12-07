package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaScrubRepairBatchPreservesNewerObject(t *testing.T) {
	const bucket = "test-bucket"
	objects := map[string]string{"damaged": "first object", "missing": "second object", "updated": "older object"}
	f := newReplicaRepairFixture(t, objects)
	read := func(path string) []byte {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	write := func(path string, contents []byte) {
		t.Helper()
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	payload := func(key, id string) string {
		return filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), id+".data")
	}
	paths := make(map[string]string)
	for key, body := range objects {
		object, file, err := f.primary.Get(bucket, key)
		if err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		paths[key] = payload(key, object.ID)
		write(paths[key], bytes.Repeat([]byte("x"), len(body)))
	}
	stateDir := filepath.Join(f.dir, "follower-evidence")
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{StateDir: stateDir, MaxBytes: 1024})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != int64(len(objects)) {
		t.Fatal(scrub, err)
	}
	findings := func() []objectnode.ScrubFindingView {
		t.Helper()
		page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{StateDir: stateDir, Findings: true, MaxFindings: 10})
		if err != nil || page.Findings == nil || len(page.Findings.Items) != len(objects) {
			t.Fatal(page, err)
		}
		return page.Findings.Items
	}
	body, err := json.Marshal(findings())
	if err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(f.dir, "findings.json")
	write(export, body)
	backupBundle, donorBundle := filepath.Join(f.dir, "backup-bundle"), filepath.Join(f.dir, "donor-bundle")
	for _, source := range []struct {
		flag, path, bundle string
	}{
		{"--backup-dir", f.seed, backupBundle},
		{"--replica-dir", f.donor, donorBundle},
	} {
		args := []string{"prepare-scrub-repair-batch", source.flag, source.path, "--findings-file", export, "--bundle", source.bundle}
		if err := run(t.Context(), args, io.Discard); err != nil {
			t.Fatal(err)
		}
	}

	const newerBody = "new object value"
	newer, err := f.primary.Put(t.Context(), bucket, "updated", strings.NewReader(newerBody), int64(len(newerBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	current := f.catchUp(t, f.follower)
	if current.AppliedSequence <= scrub.Current.AppliedSequence {
		t.Fatal("fixture did not advance past the finding", current)
	}
	if err := os.Remove(paths["missing"]); err != nil {
		t.Fatal(err)
	}
	cursorPath := filepath.Join(f.follower, "replication", "state.json")
	cursor := read(cursorPath)

	repair := func(directory, bundle string, apply bool, expected map[string]string) objectnode.ScrubRepairBatchReport {
		t.Helper()
		args := []string{"replica-scrub-repair-batch", "--data-dir", directory, "--bundle", bundle, "--state-dir", stateDir}
		if apply {
			args = append(args, "--apply")
		}
		var output bytes.Buffer
		err := run(t.Context(), args, &output)
		var report objectnode.ScrubRepairBatchReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || err == nil || report.Passed ||
			report.Apply != apply || report.Destination == nil || len(report.Entries) != len(expected) {
			t.Fatalf("expected a partial batch verdict, got %s, command error %v, JSON error %v", output.Bytes(), err, decodeErr)
		}
		for _, entry := range report.Entries {
			if want := expected[entry.Target.Key]; entry.Status != want {
				t.Fatalf("%s status = %s, want %s, detail %s", entry.Target.Key, entry.Status, want, entry.Detail)
			}
			delete(expected, entry.Target.Key)
		}
		return report
	}
	repair(f.donor, backupBundle, true, map[string]string{"damaged": "failed", "missing": "failed", "updated": "failed"})
	preview := repair(f.follower, backupBundle, false, map[string]string{"damaged": "ready", "missing": "ready", "updated": "superseded"})
	if preview.BackupID == "" || preview.Destination.NodeID != current.NodeID || preview.Destination.AppliedHash != current.AppliedHash ||
		string(read(paths["damaged"])) != strings.Repeat("x", len(objects["damaged"])) {
		t.Fatal("preview did not identify the destination or was not read-only", preview)
	}
	if _, err := os.Lstat(paths["missing"]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote the missing payload", err)
	}
	repair(f.follower, backupBundle, true, map[string]string{"damaged": "repaired", "missing": "repaired", "updated": "superseded"})
	retry := repair(f.follower, donorBundle, true, map[string]string{"damaged": "already_healthy", "missing": "already_healthy", "updated": "superseded"})
	if retry.Replica == nil || retry.Replica.NodeID == current.NodeID || retry.Replica.StreamID != current.StreamID ||
		string(read(paths["damaged"])) != objects["damaged"] || string(read(paths["missing"])) != objects["missing"] ||
		string(read(payload("updated", newer.ID))) != newerBody || !bytes.Equal(cursor, read(cursorPath)) {
		t.Fatal("repair failed to restore exact bytes or changed the newer object or cursor", retry)
	}
	if _, err := os.Lstat(paths["updated"]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repair recreated a superseded payload", err)
	}
	for _, finding := range findings() {
		updated := finding.Target.Key == "updated"
		if finding.Replica == nil || *finding.Replica != scrub.Current || !finding.CurrentKnown || finding.Current == updated ||
			!updated && (finding.State != "verified" || finding.LastVerifiedAt.IsZero()) || updated && finding.State != "detected" {
			t.Fatal("unexpected post-repair finding", finding)
		}
	}
	report, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || report.Reason != objectnode.ReplicaPreflightFenceRequired ||
		report.Verification == nil || report.Verification.State != "verified" {
		t.Fatal(report, err)
	}
	if err := f.primary.Close(); err != nil {
		t.Fatal(err)
	}
	args := []string{"replica-scrub-repair-batch", "--data-dir", filepath.Join(f.dir, "primary"),
		"--bundle", backupBundle, "--state-dir", stateDir, "--apply"}
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("replica repair accepted a stopped primary", err)
	}
}
