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

func TestRepairPlanVerifiesOfflineFollowerData(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	const bucket = "test-bucket"
	put := func(key string) (objectnode.Object, string) {
		t.Helper()
		object, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), object.ID+".data")
		return object, path
	}
	planned, plannedRelative := put("planned")
	unplanned, unplannedRelative := put("unplanned")
	position := f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	plannedPath := filepath.Join(f.follower, plannedRelative)
	unplannedPath := filepath.Join(f.follower, unplannedRelative)
	if err := os.Remove(plannedPath); err != nil {
		t.Fatal(err)
	}
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 1 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 1 || page.Findings.Items[0].Target.BlobID != planned.ID {
		t.Fatal(page, err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	input, planDir, outputDir := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "plan"), filepath.Join(f.dir, "bundles")
	data, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	write(input, data)
	if err := f.primary.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", f.donor,
		"--findings-file", input, "--plan-dir", planDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"prepare-scrub-repair-plan", "--plan-dir", planDir, "--output-dir", outputDir}, io.Discard); err != nil {
		t.Fatal(err)
	}

	base := []string{"replica-scrub-repair-plan", "--plan-dir", planDir, "--output-dir", outputDir, "--data-dir", f.follower, "--apply"}
	checkpoint := filepath.Join(f.dir, "verify.db")
	if err := run(t.Context(), append(append([]string{}, base...), "--verify-checkpoint", checkpoint), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted verification options without verification", err)
	}
	if err := run(t.Context(), append(append([]string{}, base...), "--verify-data",
		"--verify-checkpoint", filepath.Join(f.follower, "verify.db")), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted a verification checkpoint inside the follower", err)
	}
	if _, err := os.Lstat(plannedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid verification options changed the planned payload", err)
	}
	write(unplannedPath, []byte(strings.Repeat("x", int(unplanned.Size))))
	args := append(append([]string{}, base...), "--verify-data", "--verify-workers", "2",
		"--verify-max-issues", "4", "--verify-bytes-per-second", "1048576", "--verify-checkpoint", checkpoint)
	readReport := func(out *bytes.Buffer) objectnode.ScrubRepairPlanApplicationReport {
		t.Helper()
		var report objectnode.ScrubRepairPlanApplicationReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Verification == nil || len(report.Entries) != 1 ||
			report.Destination.NodeID != position.NodeID || report.Destination.AppliedSequence != position.AppliedSequence ||
			report.Destination.AppliedHash != position.AppliedHash || report.Entries[0].Target.BlobID != planned.ID {
			t.Fatal(out.String(), err)
		}
		return report
	}
	var out, diagnostics bytes.Buffer
	err = runReplicaScrubRepairPlan(t.Context(), append(append([]string{}, args[1:]...), "--verify-progress"), &out, &diagnostics)
	first := readReport(&out)
	if !errors.Is(err, objectnode.ErrDigest) || first.Passed || first.Entries[0].Status != "repaired" ||
		first.Verification.State != "failed" || len(first.Verification.Issues) != 1 ||
		first.Verification.Issues[0].Path != filepath.ToSlash(unplannedRelative) || first.Verification.Issues[0].Reason != "checksum_mismatch" {
		t.Fatal(first, err)
	}
	if !strings.Contains(diagnostics.String(), `"event":"replica_verification_progress"`) {
		t.Fatal("expected verification progress", diagnostics.String())
	}
	if body, err := os.ReadFile(plannedPath); err != nil || string(body) != planned.Key {
		t.Fatal("expected planned repair to survive verification failure", string(body), err)
	}

	oldReport, reportPath := filepath.Join(f.dir, "before-compaction.json"), filepath.Join(f.dir, "repair-report.json")
	write(oldReport, out.Bytes())
	importArgs := []string{"replica-scrub", "--data-dir", f.follower, "--from-repair-report"}
	if err := run(t.Context(), []string{"replica-scrub", "--data-dir", f.donor, "--from-repair-report", oldReport}, io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a different follower's repair report", err)
	}
	if err := run(t.Context(), append(append([]string{}, importArgs...), oldReport, "--from-preflight", oldReport), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted two report selectors", err)
	}
	write(unplannedPath, []byte(unplanned.Key))
	compacted, err := objectnode.CompactJournal(t.Context(), f.follower, -1)
	if err != nil || compacted.RecordsPruned == 0 || compacted.Status.AppliedHash != position.AppliedHash {
		t.Fatal(compacted, err)
	}
	write(unplannedPath, []byte(strings.Repeat("x", int(unplanned.Size))))
	if err := run(t.Context(), append(importArgs, oldReport), io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a report from before compaction", err)
	}

	out.Reset()
	err = run(t.Context(), args, &out)
	current := readReport(&out)
	if !errors.Is(err, objectnode.ErrDigest) || current.VerificationPositionSHA256 == "" ||
		current.VerificationPositionSHA256 == first.VerificationPositionSHA256 {
		t.Fatal("expected a new verification position after compaction", current, err)
	}
	write(reportPath, out.Bytes())

	out.Reset()
	if err := run(t.Context(), append(append([]string{}, importArgs...), reportPath, "--max-bytes", "1"), &out); err != nil {
		t.Fatal(out.String(), err)
	}
	var targeted objectnode.ReplicaScrubReport
	if err := json.Unmarshal(out.Bytes(), &targeted); err != nil || !targeted.Status.Targeted || targeted.Status.State != "running" {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	err = run(t.Context(), []string{"replica-scrub", "--data-dir", f.follower, "--max-bytes", "4096"}, &out)
	if decodeErr := json.Unmarshal(out.Bytes(), &targeted); decodeErr != nil || err == nil ||
		!targeted.Status.Targeted || targeted.Status.State != "complete" || targeted.Status.Targets != 1 || targeted.Status.Failures != 1 {
		t.Fatal(out.String(), err, decodeErr)
	}
	followup, nextPlan, nextOutput := filepath.Join(f.dir, "follow-up.json"), filepath.Join(f.dir, "next-plan"), filepath.Join(f.dir, "next-bundles")
	if err := run(t.Context(), []string{"replica-scrub", "--data-dir", f.follower, "--export-findings", followup}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", f.donor,
		"--findings-file", followup, "--plan-dir", nextPlan}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"prepare-scrub-repair-plan", "--plan-dir", nextPlan, "--output-dir", nextOutput}, io.Discard); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = run(t.Context(), []string{"replica-scrub-repair-plan", "--plan-dir", nextPlan, "--output-dir", nextOutput,
		"--data-dir", f.follower, "--apply", "--verify-data", "--verify-checkpoint", checkpoint}, &out)
	var repaired objectnode.ScrubRepairPlanApplicationReport
	if decodeErr := json.Unmarshal(out.Bytes(), &repaired); decodeErr != nil || err != nil || !repaired.Passed ||
		len(repaired.Entries) != 1 || repaired.Entries[0].Target.BlobID != unplanned.ID || repaired.Entries[0].Status != "repaired" ||
		repaired.Verification == nil || repaired.Verification.State != "verified" {
		t.Fatal(out.String(), err, decodeErr)
	}
	out.Reset()
	if err := run(t.Context(), append(importArgs, reportPath), &out); err != nil {
		t.Fatal("healthy payload was still reported as damaged", out.String(), err)
	}
	if err := json.Unmarshal(out.Bytes(), &targeted); err != nil || targeted.Status.State != "complete" ||
		targeted.Status.Failures != 0 || targeted.Status.Verified != 1 {
		t.Fatal(out.String(), err)
	}

	out.Reset()
	err = run(t.Context(), args, &out)
	second := readReport(&out)
	if err != nil || !second.Passed || second.Entries[0].Status != "already_healthy" ||
		second.Verification.State != "verified" || second.Verification.FilesReused == 0 {
		t.Fatal(second, err)
	}

	write(filepath.Join(f.follower, "scrub", "progress.json"), []byte("{}"))
	out.Reset()
	err = run(t.Context(), args, &out)
	metadata := readReport(&out)
	if !errors.Is(err, objectnode.ErrCorrupt) || metadata.Passed || metadata.Entries[0].Status != "already_healthy" ||
		metadata.Verification.State != "failed" || metadata.Verification.Phase != "catalog" {
		t.Fatal(metadata, err)
	}
}
