package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestPrepareJournalRepairFromLivePrimary(t *testing.T) {
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	// A single range cannot carry this payload.
	body := strings.Repeat("p", int(api.ObjectNodeReplicationChunkBytes)+513)
	object, err := f.primary.Put(t.Context(), "test-bucket", "payload", strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.primary.Put(t.Context(), "test-bucket", "later", strings.NewReader("newer record"), 12, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	position := f.catchUp(t, f.follower)
	damaged := []byte(body)
	damaged[len(damaged)-1] = 'x'
	relative := filepath.Join("replication", "blobs", object.SHA256+".data")
	primaryPayload := filepath.Join(f.dir, "primary", relative)
	followerPayload := filepath.Join(f.follower, relative)
	write := func(path string, contents []byte) {
		t.Helper()
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(followerPayload, damaged)
	if report, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: int64(4 * len(body))}); err != nil ||
		report.Status.State != "complete" || report.Status.Failures != 1 {
		t.Fatal(report, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 1 {
		t.Fatal(page, err)
	}
	finding := page.Findings.Items[0]
	if finding.Target.Kind != "journal_blob" || finding.Target.SHA256 != object.SHA256 || finding.Replica == nil {
		t.Fatal(finding)
	}
	payload, err := json.Marshal(finding)
	if err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(f.dir, "finding.json")
	write(export, payload)
	prepare := func(endpoint, bundle string) (objectnode.JournalRepairBundle, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), []string{"prepare-journal-repair", "--source", endpoint, "--finding-file", export, "--bundle", bundle}, &out)
		var result objectnode.JournalRepairBundle
		if err != nil {
			if out.Len() != 0 {
				t.Fatal("failed preparation emitted a bundle", out.String(), err)
			}
			if _, statErr := os.Lstat(bundle); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatal("failed preparation published a bundle", bundle, statErr, err)
			}
			return result, err
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(out.String(), err)
		}
		return result, nil
	}
	bundleDir := filepath.Join(f.dir, "bundle")
	foreign := newRepairFixture(t, nil, false)
	if _, err := prepare(foreign.endpoint, bundleDir); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("accepted a primary from a different stream", err)
	}
	unrelatedPosition := *finding.Replica
	unrelatedPosition.AppliedHash = strings.Repeat("0", 64)
	forkedFinding := finding
	forkedFinding.Replica = &unrelatedPosition
	forkedExport, err := json.Marshal(forkedFinding)
	if err != nil {
		t.Fatal(err)
	}
	write(export, forkedExport)
	if _, err := prepare(f.endpoint, bundleDir); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("accepted a different applied hash in the same stream", err)
	}
	write(export, payload)

	write(primaryPayload, damaged)
	if _, err := prepare(f.endpoint, bundleDir); !errors.Is(err, objectnode.ErrDigest) {
		t.Fatal("accepted corrupt bytes from the primary's last range", err)
	}
	write(primaryPayload, []byte(body))
	bundle, err := prepare(f.endpoint, bundleDir)
	if err != nil || bundle.FindingID != finding.ID || bundle.Target != finding.Target || bundle.Primary == nil ||
		bundle.Primary.StreamID != position.StreamID || bundle.Primary.NodeID != position.PrimaryID ||
		bundle.Primary.AppliedHash != position.AppliedHash || bundle.Primary.ReferenceSequence >= position.AppliedSequence {
		t.Fatal(bundle, err)
	}
	for _, want := range []string{"ready", "repaired", "already_healthy"} {
		args := []string{"replica-journal-repair", "--data-dir", f.follower, "--bundle", bundleDir}
		if want != "ready" {
			args = append(args, "--apply")
		}
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil {
			t.Fatal(want, err)
		}
		var report objectnode.JournalRepairReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Status != want ||
			report.Primary == nil || *report.Primary != *bundle.Primary || report.Destination == nil || report.Destination.NodeID != position.NodeID {
			t.Fatal(out.String(), err)
		}
		expected := []byte(body)
		if want == "ready" {
			expected = damaged
		}
		if contents, err := os.ReadFile(followerPayload); err != nil || !bytes.Equal(contents, expected) {
			t.Fatal("unexpected follower payload after", want, err)
		}
	}
	preflight, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || preflight.Reason != objectnode.ReplicaPreflightFenceRequired || preflight.Verification == nil || preflight.Verification.State != "verified" {
		t.Fatal(preflight, err)
	}

	options := objectnode.DefaultCompactionOptions()
	options.TriggerRecords, options.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.primary.ReplicationStatus()
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal("source did not compact to the follower's applied position", head, err)
	}
	// An unreferenced copy on disk must not count as a retained payload.
	write(primaryPayload, []byte(body))
	if _, err := prepare(f.endpoint, filepath.Join(f.dir, "pruned-bundle")); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("prepared a bundle after the source pruned its journal reference", err)
	}
}
