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

func TestPlanScrubRepairBatchFromMultipleSources(t *testing.T) {
	f := newReplicaRepairFixture(t, nil)
	secondDonor := filepath.Join(f.dir, "second-donor")
	if _, err := objectnode.BootstrapReplica(t.Context(), f.seed, secondDonor); err != nil {
		t.Fatal(err)
	}
	foreign := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket = "test-bucket"
	put := func(key string) objectnode.Object {
		t.Helper()
		o, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	primaryObject, firstJournal, secondJournal, uncovered := put("object"), put("first"), put("second"), put("uncovered")
	position := f.catchUp(t, f.follower)
	f.catchUp(t, f.donor)
	f.catchUp(t, secondDonor)
	compaction := objectnode.DefaultCompactionOptions()
	compaction.TriggerRecords, compaction.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), compaction); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.primary.ReplicationStatus()
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal("expected primary to prune the selected references", head, err)
	}
	journalPath := func(root string, o objectnode.Object) string {
		return filepath.Join(root, "replication", "blobs", o.SHA256+".data")
	}
	repaired := map[string]string{
		filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(primaryObject.Key))), primaryObject.ID+".data"): primaryObject.Key,
		journalPath(f.follower, firstJournal):  firstJournal.Key,
		journalPath(f.follower, secondJournal): secondJournal.Key,
	}
	uncoveredPath := journalPath(f.follower, uncovered)
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	for path := range repaired {
		remove(path)
	}
	remove(uncoveredPath)
	remove(journalPath(f.donor, secondJournal))
	remove(journalPath(f.donor, uncovered))
	remove(journalPath(secondDonor, uncovered))

	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: 4096})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 4 {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 4 {
		t.Fatal(page, err)
	}
	input, planDir := filepath.Join(f.dir, "findings.json"), filepath.Join(f.dir, "source-plan")
	body, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, body, 0o600); err != nil {
		t.Fatal(err)
	}
	var transfers atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get(objectnode.ReplicationQuery) {
		case "blob", objectnode.ReplicationRepairObjects:
			transfers.Add(1)
		}
		f.handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	args := []string{"plan-scrub-repair-batch", "--source", server.URL, "--replica-dir", f.donor,
		"--replica-dir", foreign.follower, "--replica-dir", secondDonor, "--findings-file", input}
	if err := run(t.Context(), append(args, "--plan-dir", filepath.Join(f.donor, "plan")), io.Discard); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted a plan directory inside a donor", err)
	}
	args = append(args, "--plan-dir", planDir)
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil || transfers.Load() != 0 {
		t.Fatal(out.String(), transfers.Load(), err)
	}
	var plan objectnode.ScrubRepairMultiSourcePlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || plan.FollowerID != position.NodeID || plan.StreamID != position.StreamID ||
		plan.AssignedCount != 3 || plan.AssignedBytes != primaryObject.Size+firstJournal.Size+secondJournal.Size ||
		len(plan.Sources) != 4 || len(plan.Entries) != 4 {
		t.Fatal(out.String(), err)
	}
	report, err := os.ReadFile(filepath.Join(planDir, "plan.json"))
	if err != nil || !bytes.Equal(report, bytes.TrimSpace(out.Bytes())) {
		t.Fatal("published report differs from command output", err)
	}
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatal("plan was allowed to overwrite an existing directory", err)
	}
	if source := plan.Sources[2]; source.ID != "donor-2" || source.AssignedFindings != "" || !strings.Contains(source.Error, objectnode.ErrReplicationFork.Error()) {
		t.Fatal("expected foreign donor to be reported and skipped", source)
	}
	wantAssignments := map[string]string{
		primaryObject.ID: "primary", firstJournal.SHA256: "donor-1", secondJournal.SHA256: "donor-3", uncovered.SHA256: "",
	}
	for i, entry := range plan.Entries {
		if entry.FindingID != page.Findings.Items[i].ID || entry.Source != wantAssignments[entry.Target.BlobID] {
			t.Fatal(entry, wantAssignments)
		}
		if entry.Target.SHA256 == uncovered.SHA256 {
			wantChecks := []string{"no_retained_reference", "missing_payload", "source_unavailable", "missing_payload"}
			if len(entry.Checks) != len(wantChecks) {
				t.Fatal(entry.Checks)
			}
			for j, check := range entry.Checks {
				if check.Source != plan.Sources[j].ID || string(check.Status) != wantChecks[j] {
					t.Fatal(check, wantChecks[j])
				}
			}
		}
	}

	readSelection := func(path string) objectnode.ScrubFindingView {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var findings []objectnode.ScrubFindingView
		if err := json.Unmarshal(data, &findings); err != nil || len(findings) != 1 {
			t.Fatal(string(data), err)
		}
		return findings[0]
	}
	if actual := readSelection(plan.UnresolvedFindings); actual.Target.SHA256 != uncovered.SHA256 {
		t.Fatal("wrong unresolved finding", actual)
	}
	for _, source := range plan.Sources {
		if source.AssignedCount == 0 {
			continue
		}
		finding := readSelection(source.AssignedFindings)
		if wantAssignments[finding.Target.BlobID] != source.ID {
			t.Fatal("finding exported for the wrong source", finding, source)
		}
		bundle := filepath.Join(f.dir, source.ID+"-bundle")
		prepare := []string{"prepare-scrub-repair-batch", "--findings-file", source.AssignedFindings, "--bundle", bundle}
		if source.Primary != nil {
			prepare = append(prepare, "--source", source.Endpoint)
		} else {
			prepare = append(prepare, "--replica-dir", source.ReplicaDir)
		}
		if err := run(t.Context(), prepare, io.Discard); err != nil {
			t.Fatal(source.ID, err)
		}
		if err := run(t.Context(), []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle, "--apply"}, io.Discard); err != nil {
			t.Fatal(source.ID, err)
		}
	}
	for path, want := range repaired {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatal(path, string(data), err)
		}
	}
	if _, err := os.Lstat(uncoveredPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unresolved payload was modified", err)
	}
}
