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

func TestPlanScrubRepairBatchFromPausedDonor(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	const bucket = "test-bucket"
	put := func(key string) objectnode.Object {
		t.Helper()
		o, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	pruned := put("pruned")
	f.catchUp(t, f.donor)
	if _, err := objectnode.CompactJournal(t.Context(), f.donor, -1); err != nil {
		t.Fatal(err)
	}
	available, missing := put("available"), put("missing")
	upload, err := f.primary.CreateMultipart(bucket, "upload", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const partBody = "exact part bytes"
	part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(partBody),
		int64(len(partBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	affected := f.catchUp(t, f.follower)
	donor := f.catchUp(t, f.donor)
	journalPath := func(root string, object objectnode.Object) string {
		return filepath.Join(root, "replication", "blobs", object.SHA256+".data")
	}
	partPath := func(root string) string {
		return filepath.Join(root, "multipart", upload.ID, "parts", "1", part.Object.ID+".data")
	}
	objectPath := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
		"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(available.Key))), available.ID+".data")
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unavailable := []string{journalPath(f.follower, pruned), journalPath(f.follower, missing), partPath(f.follower)}
	for _, path := range append(unavailable, objectPath, journalPath(f.follower, available)) {
		remove(path)
	}
	remove(journalPath(f.donor, missing))
	write(partPath(f.donor), "x")
	// A leftover file cannot prove that its compacted record is still retained.
	write(journalPath(f.donor, pruned), pruned.Key)
	// Planning checks metadata. Only preparation can detect same-sized damage.
	write(journalPath(f.donor, available), strings.Repeat("x", int(available.Size)))

	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{IncludeParts: true, MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 5 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 5 {
		t.Fatal(page, err)
	}
	input := filepath.Join(f.dir, "donor-plan-findings.json")
	body, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	write(input, string(body))

	args := []string{"plan-scrub-repair-batch", "--replica-dir", f.donor, "--findings-file", input}
	if err := run(t.Context(), append(args, "--source", f.endpoint), io.Discard); err == nil {
		t.Fatal("accepted two sources")
	}
	if err := run(t.Context(), append(args, "--eligible-findings", filepath.Join(f.donor, "eligible.json")), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("allowed an export into the donor", err)
	}
	eligible := filepath.Join(f.dir, "donor-eligible.json")
	foreign := newRepairFixture(t, nil, false)
	foreignArgs := []string{"plan-scrub-repair-batch", "--replica-dir", foreign.follower, "--findings-file", input, "--eligible-findings", eligible}
	if err := run(t.Context(), foreignArgs, io.Discard); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("accepted foreign donor", err)
	}
	if _, err := os.Lstat(eligible); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("foreign donor produced eligible findings", err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), append(args, "--eligible-findings", eligible), &out); err != nil {
		t.Fatal(err)
	}
	resolvedEligible, err := filepath.EvalSymlinks(eligible)
	if err != nil {
		t.Fatal(err)
	}
	var plan objectnode.ScrubRepairPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || plan.Replica == nil || plan.Replica.NodeID != donor.NodeID ||
		plan.Replica.AppliedHash != donor.AppliedHash || plan.Primary.NodeID != "" || plan.FollowerID != affected.NodeID ||
		plan.AvailableCount != 2 || plan.AvailableBytes != 2*available.Size || len(plan.Entries) != len(page.Findings.Items) || plan.EligibleFindings != resolvedEligible {
		t.Fatal(out.String(), err)
	}
	want := map[string]string{
		pruned.SHA256:    "no_retained_reference",
		missing.SHA256:   "missing_payload",
		part.Object.ID:   "wrong_size",
		available.ID:     "available",
		available.SHA256: "available",
	}
	for i, entry := range plan.Entries {
		if entry.FindingID != page.Findings.Items[i].ID || string(entry.Status) != want[entry.Target.BlobID] {
			t.Fatal(entry)
		}
		if entry.Target.Kind == "journal_blob" && entry.Status != "no_retained_reference" {
			if entry.JournalReference == nil || entry.JournalReference.Sequence <= donor.BaseSequence {
				t.Fatal("missing retained donor proof", entry)
			}
		} else if entry.JournalReference != nil {
			t.Fatal("unexpected donor proof", entry)
		}
	}
	export, err := os.ReadFile(eligible)
	if err != nil {
		t.Fatal(err)
	}
	var selected []objectnode.ScrubFindingView
	if err := json.Unmarshal(export, &selected); err != nil || len(selected) != 2 {
		t.Fatal(string(export), err)
	}
	for _, finding := range selected {
		if want[finding.Target.BlobID] != "available" || finding.Replica == nil || finding.Replica.NodeID != affected.NodeID {
			t.Fatal(finding)
		}
	}

	bundle := filepath.Join(f.dir, "eligible-bundle")
	prepare := []string{"prepare-scrub-repair-batch", "--replica-dir", f.donor, "--findings-file", eligible, "--bundle", bundle}
	if err := run(t.Context(), prepare, io.Discard); !errors.Is(err, objectnode.ErrDigest) {
		t.Fatal("preparation accepted same-size corruption", err)
	}
	write(journalPath(f.donor, available), available.Key)
	if err := run(t.Context(), prepare, io.Discard); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle, "--apply"}, &out); err != nil {
		t.Fatal(out.String(), err)
	}
	var report objectnode.ScrubRepairBatchReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Passed || len(report.Entries) != 2 {
		t.Fatal(out.String(), err)
	}
	for _, entry := range report.Entries {
		if entry.Status != "repaired" {
			t.Fatal(entry)
		}
	}
	for _, path := range []string{objectPath, journalPath(f.follower, available)} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != available.Key {
			t.Fatal(path, string(data), err)
		}
	}
	for _, path := range unavailable {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("modified a payload outside the eligible subset", path, err)
		}
	}
}
