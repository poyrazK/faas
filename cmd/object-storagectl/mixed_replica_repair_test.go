package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestLivePrimaryMixedFollowerRepair(t *testing.T) {
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket, objectBody, partBody = "test-bucket", "committed object", "active part"
	put := func(key, body string) objectnode.Object {
		t.Helper()
		o, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	object := put("object", objectBody)
	journalBody := strings.Repeat("j", int(api.ObjectNodeReplicationChunkBytes)+513)
	journalObject := put("retained", journalBody)
	upload, err := f.primary.CreateMultipart(bucket, "upload", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(partBody), int64(len(partBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	position := f.catchUp(t, f.follower)
	objectPath := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
		"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(object.Key))), object.ID+".data")
	partPath := filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data")
	journalPath := func(root, digest string) string {
		return filepath.Join(root, "replication", "blobs", digest+".data")
	}
	firstJournal := journalPath(f.follower, journalObject.SHA256)
	lastJournal := journalPath(f.follower, part.Object.SHA256)
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assertContent := func(path, body string) {
		t.Helper()
		actual, err := os.ReadFile(path)
		if err != nil || string(actual) != body {
			t.Fatal("wrong payload", path, err)
		}
	}
	write(objectPath, strings.Repeat("x", len(objectBody)))
	write(partPath, strings.Repeat("x", len(partBody)))
	write(lastJournal, "short")
	if err := os.Remove(firstJournal); err != nil {
		t.Fatal(err)
	}
	report, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{
		IncludeParts: true, MaxBytes: int64(4 * len(journalBody)),
	})
	if err != nil || report.Status.State != "complete" || report.Status.Failures != 4 {
		t.Fatal(report, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 4 {
		t.Fatal(page, err)
	}
	byID := make(map[string]objectnode.ScrubFindingView)
	for _, finding := range page.Findings.Items {
		byID[finding.Target.BlobID] = finding
	}
	findings := []objectnode.ScrubFindingView{byID[object.ID], byID[journalObject.SHA256], byID[part.Object.ID], byID[part.Object.SHA256]}
	data, err := json.Marshal(findings)
	if err != nil {
		t.Fatal(err)
	}
	export, bundlePath := filepath.Join(f.dir, "mixed-findings.json"), filepath.Join(f.dir, "mixed-bundle")
	write(export, string(data))

	var journalPages atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(objectnode.ReplicationQuery) == "entries" {
			journalPages.Add(1)
		}
		f.handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	args := []string{"prepare-scrub-repair-batch", "--source", server.URL, "--findings-file", export, "--bundle", bundlePath}
	primaryJournal := journalPath(filepath.Join(f.dir, "primary"), journalObject.SHA256)
	if err := os.Remove(primaryJournal); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), findings[1].ID) || out.Len() != 0 {
		t.Fatal("prepared a batch without a source payload", out.String(), err)
	}
	if _, err := os.Stat(bundlePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed preparation published a batch", err)
	}
	write(primaryJournal, journalBody)
	journalPages.Store(0)
	if err := run(t.Context(), args, &out); err != nil || journalPages.Load() != 1 {
		t.Fatal("expected one shared journal scan", journalPages.Load(), err)
	}
	var bundle objectnode.ScrubRepairBatch
	if err := json.Unmarshal(out.Bytes(), &bundle); err != nil || bundle.Primary == nil || bundle.FollowerID != position.NodeID ||
		len(bundle.Entries) != len(findings) || bundle.Entries[1].JournalReference == nil || bundle.Entries[3].JournalReference == nil ||
		bundle.Entries[1].JournalReference.Sequence >= bundle.Entries[3].JournalReference.Sequence {
		t.Fatal(out.String(), err)
	}

	repair := func(apply, pass bool, statuses ...string) {
		t.Helper()
		args := []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundlePath}
		if apply {
			args = append(args, "--apply")
		}
		out.Reset()
		err := run(t.Context(), args, &out)
		var report objectnode.ScrubRepairBatchReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || (err == nil) != pass ||
			report.Passed != pass || report.Destination == nil || report.Destination.AppliedHash != position.AppliedHash || len(report.Entries) != len(statuses) {
			t.Fatal(out.String(), err, decodeErr)
		}
		for i, status := range statuses {
			if report.Entries[i].Status != status {
				t.Fatalf("%s: got %s, want %s (%s)", report.Entries[i].Target.Kind, report.Entries[i].Status, status, report.Entries[i].Detail)
			}
		}
	}
	repair(false, true, "ready", "ready", "ready", "ready")
	if _, err := os.Lstat(firstJournal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote the missing payload", err)
	}
	repair(true, true, "repaired", "repaired", "repaired", "repaired")
	repair(true, true, "already_healthy", "already_healthy", "already_healthy", "already_healthy")
	for path, body := range map[string]string{objectPath: objectBody, partPath: partBody, firstJournal: journalBody, lastJournal: partBody} {
		assertContent(path, body)
	}
	if _, err := objectnode.CompactJournal(t.Context(), f.follower, bundle.Entries[1].JournalReference.Sequence); err != nil {
		t.Fatal(err)
	}
	write(objectPath, strings.Repeat("x", len(objectBody)))
	repair(true, false, "repaired", "superseded", "already_healthy", "already_healthy")
	if _, err := os.Lstat(firstJournal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repair recreated a pruned payload", err)
	}
	preflight, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || preflight.Verification == nil || preflight.Verification.State != "verified" {
		t.Fatal(preflight, err)
	}
}
