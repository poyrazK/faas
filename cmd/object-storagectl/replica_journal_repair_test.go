package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/s3gateway"
)

type replicaRepairFixture struct {
	dir, seed, follower, donor string
	endpoint                   string
	handler                    *s3gateway.DiskHandler
	primary                    *objectnode.Store
	source                     *objectnode.HTTPReplicationSource
}

const replicaRepairTestCredential = "replica-repair-test"

func newReplicaRepairFixture(t *testing.T, objects map[string]string) replicaRepairFixture {
	t.Helper()
	return newRepairFixture(t, objects, true)
}

func newRepairFixture(t *testing.T, objects map[string]string, withDonor bool) replicaRepairFixture {
	t.Helper()
	dir := t.TempDir()
	data, seed := filepath.Join(dir, "primary"), filepath.Join(dir, "seed")
	follower := filepath.Join(dir, "follower")
	primary, err := objectnode.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.CreateBucket("test-bucket"); err != nil {
		_ = primary.Close()
		t.Fatal(err)
	}
	for key, body := range objects {
		if _, err := primary.Put(t.Context(), "test-bucket", key, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{}); err != nil {
			_ = primary.Close()
			t.Fatal(err)
		}
	}
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := objectnode.EnableReplication(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	if _, err := objectnode.Backup(t.Context(), data, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := objectnode.BootstrapReplica(t.Context(), seed, follower); err != nil {
		t.Fatal(err)
	}
	var donor string
	if withDonor {
		donor = filepath.Join(dir, "donor")
		if _, err := objectnode.BootstrapReplica(t.Context(), seed, donor); err != nil {
			t.Fatal(err)
		}
	}
	primary, err = objectnode.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = primary.Close() })
	const credential = replicaRepairTestCredential
	handler, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{Store: primary, AccessKeyID: credential, SecretAccessKey: credential, Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	source, err := objectnode.NewHTTPReplicationSource(server.URL, "us-east-1", credential, credential)
	if err != nil {
		t.Fatal(err)
	}
	return replicaRepairFixture{dir: dir, seed: seed, follower: follower, donor: donor, endpoint: server.URL, handler: handler, primary: primary, source: source}
}

func (f replicaRepairFixture) catchUp(t *testing.T, path string) objectnode.ReplicationStatus {
	t.Helper()
	progress, err := objectnode.CatchUpReplica(t.Context(), path, f.source, objectnode.CatchUpOptions{
		MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || !progress.CaughtUp {
		t.Fatal(progress, err)
	}
	return progress.Local
}

func TestReplicaJournalRepairRestoresPreflight(t *testing.T) {
	fixture := newReplicaRepairFixture(t, nil)
	dir, follower, donor, source := fixture.dir, fixture.follower, fixture.donor, fixture.source
	const body = "verified journal payload"
	object, err := fixture.primary.Put(t.Context(), "test-bucket", "after-seed", strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.catchUp(t, follower)
	fixture.catchUp(t, donor)

	read := func(path string) []byte {
		t.Helper()
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return contents
	}
	write := func(path string, contents []byte) {
		t.Helper()
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	relative := "replication/blobs/" + object.SHA256 + ".data"
	payload := filepath.Join(follower, relative)
	damaged := bytes.Repeat([]byte("x"), len(body))
	write(payload, damaged)
	options := objectnode.ReplicaPreflightOptions{VerifyData: true, VerifyMaxIssues: 32}
	failed, err := objectnode.ReplicaPreflightWithOptions(t.Context(), follower, source, options)
	if !errors.Is(err, objectnode.ErrDigest) || failed.Reason != "data_verification_failed" ||
		failed.Verification == nil || failed.Verification.FailedPath != relative || failed.Local == nil {
		t.Fatal(failed, err)
	}
	journalPath := filepath.Join(follower, "replication", "log", fmt.Sprintf("%020d.json", failed.Local.AppliedSequence))
	cursorPath := filepath.Join(follower, "replication", "state.json")
	journalBefore, cursorBefore := read(journalPath), read(cursorPath)

	stateDir := filepath.Join(dir, "follower-evidence")
	scrub, err := objectnode.ReplicaScrub(t.Context(), follower, objectnode.ReplicaScrubOptions{StateDir: stateDir, MaxBytes: 1024})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != 1 {
		t.Fatal(scrub, err)
	}
	list := func() objectnode.ScrubFindingView {
		t.Helper()
		result, err := objectnode.ReplicaScrub(t.Context(), follower, objectnode.ReplicaScrubOptions{StateDir: stateDir, Findings: true, MaxFindings: 10})
		if err != nil || result.Findings == nil || len(result.Findings.Items) != 1 {
			t.Fatal(result, err)
		}
		return result.Findings.Items[0]
	}
	finding := list()
	if finding.Target.Kind != "journal_blob" || finding.State != "detected" || finding.Replica == nil ||
		*finding.Replica != scrub.Current || !finding.Current || !finding.CurrentKnown {
		t.Fatal(finding)
	}
	export, err := json.Marshal(finding)
	if err != nil {
		t.Fatal(err)
	}
	findingFile := filepath.Join(dir, "finding.json")
	write(findingFile, export)
	bundle := filepath.Join(dir, "bundle")
	if err := run(t.Context(), []string{"prepare-journal-repair", "--replica-dir", donor, "--finding-file", findingFile, "--bundle", bundle}, io.Discard); err != nil {
		t.Fatal(err)
	}
	repair := func(directory, evidence string, apply bool) (objectnode.JournalRepairReport, error) {
		t.Helper()
		args := []string{"replica-journal-repair", "--data-dir", directory, "--bundle", bundle}
		if evidence != "" {
			args = append(args, "--state-dir", evidence)
		}
		if apply {
			args = append(args, "--apply")
		}
		var output bytes.Buffer
		var report objectnode.JournalRepairReport
		if err := run(t.Context(), args, &output); err != nil {
			return report, err
		}
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(output.String(), err)
		}
		return report, nil
	}
	if _, err := repair(donor, stateDir, true); !errors.Is(err, objectnode.ErrCorrupt) {
		t.Fatal("same-stream peer accepted another follower's finding", err)
	}
	if _, err := repair(follower, "", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview should require existing replica evidence", err)
	}
	if _, err := repair(follower, bundle, true); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted the bundle as its own evidence directory", err)
	}
	evidencePath := filepath.Join(stateDir, "findings", finding.ID+".json")
	evidenceBefore := read(evidencePath)
	preview, err := repair(follower, stateDir, false)
	if err != nil || preview.Status != "ready" || preview.FindingID != finding.ID || preview.Destination == nil ||
		*preview.Destination != scrub.Current || preview.Replica.NodeID == scrub.Current.NodeID ||
		!bytes.Equal(read(payload), damaged) || !bytes.Equal(read(evidencePath), evidenceBefore) {
		t.Fatal("unexpected preview or preview changed data", preview, err)
	}
	for _, want := range []string{"repaired", "already_healthy"} {
		result, err := repair(follower, stateDir, true)
		if err != nil || result.Status != want || result.Destination == nil || *result.Destination != scrub.Current || string(read(payload)) != body {
			t.Fatal(want, result, err)
		}
	}
	if after := list(); after.State != "verified" || after.LastVerifiedAt.IsZero() || after.Replica == nil || *after.Replica != *finding.Replica {
		t.Fatal("repair did not preserve the finding's follower identity", after)
	}
	if !bytes.Equal(read(journalPath), journalBefore) || !bytes.Equal(read(cursorPath), cursorBefore) {
		t.Fatal("repair modified the journal or replication cursor")
	}
	passed, err := objectnode.ReplicaPreflightWithOptions(t.Context(), follower, source, options)
	if err != nil || passed.Reason != objectnode.ReplicaPreflightFenceRequired ||
		passed.Verification == nil || passed.Verification.State != "verified" {
		t.Fatal(passed, err)
	}
	worker, err := objectnode.OpenFollower(follower)
	if err != nil {
		t.Fatal(err)
	}
	_, busyErr := repair(follower, stateDir, true)
	if err := worker.Close(); err != nil || busyErr == nil {
		t.Fatal("repair acquired an active follower's lock", busyErr, err)
	}
	pruned, err := objectnode.CompactJournal(t.Context(), follower, -1)
	if err != nil || pruned.RecordsPruned == 0 {
		t.Fatal(pruned, err)
	}
	if _, err := repair(follower, stateDir, true); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a payload whose journal reference was pruned", err)
	}
	if _, err := os.Lstat(payload); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repair recreated the pruned blob", err)
	}
}
