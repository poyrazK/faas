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

func TestPausedDonorMixedFollowerRepair(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket, objectBody, partBody = "test-bucket", "committed object", "active part"
	object, err := f.primary.Put(t.Context(), bucket, "object", strings.NewReader(objectBody), int64(len(objectBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	upload, err := f.primary.CreateMultipart(bucket, "upload", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(partBody),
		int64(len(partBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	position := f.catchUp(t, f.follower)
	donor := f.catchUp(t, f.donor)
	compaction := objectnode.DefaultCompactionOptions()
	compaction.TriggerRecords, compaction.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), compaction); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.primary.ReplicationStatus()
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal("primary should have pruned the selected journal references", head, err)
	}

	journalPath := func(root, digest string) string {
		return filepath.Join(root, "replication", "blobs", digest+".data")
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	damaged := map[string]string{
		filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(object.Key))), object.ID+".data"): objectBody,
		filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data"): partBody,
		journalPath(f.follower, object.SHA256):                                                  objectBody,
		journalPath(f.follower, part.Object.SHA256):                                             partBody,
	}
	for path := range damaged {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(f.dir, "repair-evidence")
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{
		StateDir: state, IncludeParts: true, MaxBytes: 4096,
	})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != int64(len(damaged)) {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{StateDir: state, Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != len(damaged) {
		t.Fatal(page, err)
	}
	input, bundle := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "batch")
	writeFindings := func(findings []objectnode.ScrubFindingView) {
		t.Helper()
		body, err := json.Marshal(findings)
		if err != nil {
			t.Fatal(err)
		}
		write(input, string(body))
	}
	writeFindings(page.Findings.Items)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--source", f.endpoint, "--findings-file", input}, &out); err != nil {
		t.Fatal(err)
	}
	var plan objectnode.ScrubRepairPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || len(plan.Entries) != len(damaged) {
		t.Fatal(out.String(), err)
	}
	for _, entry := range plan.Entries {
		want := "available"
		if entry.Target.Kind == "journal_blob" {
			want = "no_retained_reference"
		}
		if string(entry.Status) != want {
			t.Fatal(entry, want)
		}
	}

	prepare := func(flag, source, destination string, output io.Writer) error {
		return run(t.Context(), []string{"prepare-scrub-repair-batch", flag, source, "--findings-file", input, "--bundle", destination}, output)
	}
	reject := func(flag, source string, want error) {
		t.Helper()
		failed := filepath.Join(f.dir, "failed-bundle")
		if err := prepare(flag, source, failed, io.Discard); !errors.Is(err, want) {
			t.Fatalf("prepare with %s from %s: got %v, want %v", flag, source, err, want)
		}
		if _, err := os.Lstat(failed); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("failed preparation published a bundle", err)
		}
	}
	reject("--source", f.endpoint, objectnode.ErrPrecondition)
	reject("--backup-dir", f.seed, objectnode.ErrInvalid)
	foreign := newRepairFixture(t, nil, false)
	reject("--replica-dir", foreign.follower, objectnode.ErrReplicationFork)

	findings := append([]objectnode.ScrubFindingView(nil), page.Findings.Items...)
	incorrect := *findings[0].Replica
	incorrect.AppliedHash = strings.Repeat("1", 64)
	findings[0].Replica = &incorrect
	writeFindings(findings)
	reject("--replica-dir", f.donor, objectnode.ErrReplicationFork)
	writeFindings(page.Findings.Items)

	donorPayload := journalPath(f.donor, object.SHA256)
	write(donorPayload, strings.Repeat("x", len(objectBody)))
	reject("--replica-dir", f.donor, objectnode.ErrDigest)
	write(donorPayload, objectBody)
	out.Reset()
	if err := prepare("--replica-dir", f.donor, bundle, &out); err != nil {
		t.Fatal(err)
	}
	var batch objectnode.ScrubRepairBatch
	if err := json.Unmarshal(out.Bytes(), &batch); err != nil || batch.Replica == nil || batch.Primary != nil ||
		batch.FollowerID != position.NodeID || batch.Replica.NodeID != donor.NodeID ||
		batch.Replica.AppliedHash != donor.AppliedHash || batch.JournalBaseSequence != donor.BaseSequence ||
		len(batch.Entries) != len(damaged) {
		t.Fatal(out.String(), err)
	}
	for _, entry := range batch.Entries {
		ref := entry.JournalReference
		if entry.Target.Kind == "journal_blob" {
			if ref == nil || ref.Sequence <= donor.BaseSequence || ref.Sequence > donor.AppliedSequence || ref.Hash == "" {
				t.Fatal(entry)
			}
		} else if ref != nil {
			t.Fatal(entry)
		}
	}
	if err := run(t.Context(), []string{"scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle}, io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("expected follower-bound bundle to require replica repair", err)
	}
	repair := func(directory string, apply bool) (objectnode.ScrubRepairBatchReport, error) {
		t.Helper()
		args := []string{"replica-scrub-repair-batch", "--data-dir", directory, "--state-dir", state, "--bundle", bundle}
		if apply {
			args = append(args, "--apply")
		}
		out.Reset()
		var report objectnode.ScrubRepairBatchReport
		if err := run(t.Context(), args, &out); err != nil {
			return report, err
		}
		err := json.Unmarshal(out.Bytes(), &report)
		return report, err
	}
	if _, err := repair(f.donor, true); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("same-stream peer accepted the bound bundle", err)
	}
	if result, err := objectnode.CompactJournal(t.Context(), f.donor, -1); err != nil || result.RecordsPruned == 0 {
		t.Fatal(result, err)
	}
	// Bytes on disk are insufficient once the donor prunes their reference.
	write(donorPayload, objectBody)
	reject("--replica-dir", f.donor, objectnode.ErrPrecondition)

	for i, want := range []string{"ready", "repaired", "already_healthy"} {
		report, err := repair(f.follower, i != 0)
		if err != nil || !report.Passed || len(report.Entries) != len(damaged) {
			t.Fatal(report, err)
		}
		for _, entry := range report.Entries {
			if entry.Status != want {
				t.Fatal(entry, want)
			}
		}
		for path, wantBytes := range damaged {
			body, err := os.ReadFile(path)
			if i == 0 {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("preview wrote a replacement", path, err)
				}
			} else if err != nil || string(body) != wantBytes {
				t.Fatal("wrong repaired payload", path, err)
			}
		}
	}
	preflight, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || preflight.Verification == nil || preflight.Verification.State != "verified" {
		t.Fatal(preflight, err)
	}
}
