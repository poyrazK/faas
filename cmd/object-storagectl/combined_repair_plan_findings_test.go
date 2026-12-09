package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestRepairPlanExportsCombinedVerificationFindings(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	const bucket = "test-bucket"
	put := func(key string) (objectnode.Object, string) {
		t.Helper()
		object, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), object.ID+".data")
		return object, path
	}
	planned, plannedPath := put("planned")
	remaining, remainingPath := put("remaining")
	extra, extraPath := put("extra")
	extraJournal := filepath.Join(f.follower, "replication", "blobs", extra.SHA256+".data")
	f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	for _, path := range []string{plannedPath, remainingPath} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 2 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 2 {
		t.Fatal(page, err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prepare := func(input, plan, output string) {
		t.Helper()
		if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--replica-dir", f.donor,
			"--findings-file", input, "--plan-dir", plan}, io.Discard); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), []string{"prepare-scrub-repair-plan", "--plan-dir", plan, "--output-dir", output}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(plan, output string, more ...string) (objectnode.ScrubRepairPlanApplicationReport, error) {
		t.Helper()
		args := []string{"replica-scrub-repair-plan", "--data-dir", f.follower, "--plan-dir", plan, "--output-dir", output, "--apply", "--verify-data"}
		var out bytes.Buffer
		err := run(t.Context(), append(args, more...), &out)
		var report objectnode.ScrubRepairPlanApplicationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatal(out.String(), err, decodeErr)
		}
		return report, err
	}
	input, plan, output := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "plan"), filepath.Join(f.dir, "bundles")
	data, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	write(input, data)
	if err := f.primary.Close(); err != nil {
		t.Fatal(err)
	}
	prepare(input, plan, output)
	var remainingID string
	for _, finding := range page.Findings.Items {
		if finding.Target.BlobID == remaining.ID {
			remainingID = finding.ID
		}
	}
	if remainingID == "" {
		t.Fatal("missing original remaining finding")
	}
	write(filepath.Join(output, "donor-1", remainingID+".data"), []byte("corrupt bundle payload"))
	write(extraPath, []byte(strings.Repeat("x", int(extra.Size))))
	if err := os.Remove(extraJournal); err != nil {
		t.Fatal(err)
	}
	combined := filepath.Join(f.dir, "combined.json")
	report, err := apply(plan, output, "--verify-max-issues", "4", "--remaining-findings", combined)
	if err == nil || report.Passed || report.Verification == nil || report.Verification.ScanStatus != "complete" ||
		report.RemainingFindings == nil || report.RemainingFindings.Count != 3 || len(report.VerificationRechecks) != 3 {
		t.Fatal(report, err)
	}
	for _, recheck := range report.VerificationRechecks {
		want := "damaged"
		if recheck.FindingID == remainingID {
			want = "already_exported"
		}
		if recheck.Status != want || recheck.FindingID == "" {
			t.Fatal(recheck)
		}
	}
	if actual, err := os.ReadFile(plannedPath); err != nil || string(actual) != planned.Key {
		t.Fatal("successful planned repair was lost", string(actual), err)
	}
	data, err = os.ReadFile(combined)
	if err != nil {
		t.Fatal(err)
	}
	var findings []objectnode.ScrubFindingView
	if err := json.Unmarshal(data, &findings); err != nil || len(findings) != 3 {
		t.Fatal(string(data), err)
	}
	want := map[string]string{remaining.ID: "missing_blob", extra.ID: "checksum_mismatch", extra.SHA256: "missing_blob"}
	for _, finding := range findings {
		if want[finding.Target.BlobID] != finding.Reason || finding.Replica == nil || *finding.Replica != report.Destination {
			t.Fatal(finding)
		}
		delete(want, finding.Target.BlobID)
	}
	if len(want) != 0 {
		t.Fatal("missing expected findings", want)
	}

	nextPlan, nextOutput := filepath.Join(f.dir, "next-plan"), filepath.Join(f.dir, "next-bundles")
	prepare(combined, nextPlan, nextOutput)
	repaired, err := apply(nextPlan, nextOutput)
	if err != nil || !repaired.Passed || len(repaired.Entries) != 3 ||
		repaired.Verification == nil || repaired.Verification.State != "verified" {
		t.Fatal(repaired, err)
	}
	for _, entry := range repaired.Entries {
		if entry.Status != "repaired" {
			t.Fatal(entry)
		}
	}
}
