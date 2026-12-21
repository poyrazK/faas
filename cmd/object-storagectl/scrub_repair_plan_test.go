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

func TestPlanScrubRepairBatchFromLivePrimary(t *testing.T) {
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket = "test-bucket"
	put := func(key string) objectnode.Object {
		t.Helper()
		object, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(key), int64(len(key)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return object
	}
	old := put("pruned")
	first := f.catchUp(t, f.follower)
	options := objectnode.DefaultCompactionOptions()
	options.TriggerRecords, options.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.primary.ReplicationStatus()
	if err != nil || head.BaseSequence != first.AppliedSequence {
		t.Fatal("expected the first payload's reference to be pruned", head, err)
	}

	healthy, replaced, missing, short := put("healthy"), put("replaced"), put("missing"), put("short")
	createUpload := func(key string) objectnode.MultipartUpload {
		t.Helper()
		upload, err := f.primary.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return upload
	}
	putPart := func(upload objectnode.MultipartUpload) objectnode.MultipartPart {
		t.Helper()
		body := upload.Key
		part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(body),
			int64(len(body)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return part
	}
	replacedUpload, closedUpload := createUpload("replaced-part"), createUpload("closed-upload")
	replacedPart, closedPart := putPart(replacedUpload), putPart(closedUpload)
	position := f.catchUp(t, f.follower)
	catalogPath := func(root string, object objectnode.Object) string {
		return filepath.Join(root, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(object.Key))), object.ID+".data")
	}
	journalPath := func(root, digest string) string {
		return filepath.Join(root, "replication", "blobs", digest+".data")
	}
	partPath := func(upload objectnode.MultipartUpload, part objectnode.MultipartPart) string {
		return filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data")
	}
	for _, path := range []string{
		catalogPath(f.follower, healthy), catalogPath(f.follower, replaced), catalogPath(f.follower, missing), catalogPath(f.follower, short),
		journalPath(f.follower, old.SHA256), journalPath(f.follower, healthy.SHA256),
		partPath(replacedUpload, replacedPart), partPath(closedUpload, closedPart),
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	report, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{IncludeParts: true, MaxBytes: 4096})
	if err != nil || report.Status.State != "complete" || report.Status.Failures != 8 {
		t.Fatal(report, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 8 {
		t.Fatal(page, err)
	}
	input := filepath.Join(f.dir, "findings.json")
	output := filepath.Join(f.dir, "eligible.json")
	encoded, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	put(replaced.Key)
	putPart(replacedUpload)
	if err := f.primary.AbortMultipart(bucket, closedUpload.Key, closedUpload.ID); err != nil {
		t.Fatal(err)
	}
	primaryRoot := filepath.Join(f.dir, "primary")
	missingPath := catalogPath(primaryRoot, missing)
	if err := os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalogPath(primaryRoot, short), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	var probes, pages, transfers atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get(objectnode.ReplicationQuery) {
		case objectnode.ReplicationRepairAvailability:
			probes.Add(1)
		case "entries":
			pages.Add(1)
		case "blob", objectnode.ReplicationRepairObjects:
			transfers.Add(1)
		}
		f.handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	args := []string{"plan-scrub-repair-batch", "--source", server.URL, "--findings-file", input, "--eligible-findings", output}
	foreign := newRepairFixture(t, nil, false)
	if err := run(t.Context(), []string{"plan-scrub-repair-batch", "--source", foreign.endpoint, "--findings-file", input, "--eligible-findings", output}, io.Discard); !errors.Is(err, objectnode.ErrReplicationFork) {
		t.Fatal("planned against a primary from another stream", err)
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("foreign primary produced an export", err)
	}

	// A structurally unsafe payload aborts the probe and leaves no partial export.
	if err := os.Symlink(catalogPath(primaryRoot, healthy), missingPath); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, io.Discard); err == nil {
		t.Fatal("unsafe source payload produced a plan")
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed plan published a subset", err)
	}
	if err := os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}
	probes.Store(0)
	pages.Store(0)
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	var plan objectnode.ScrubRepairPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || plan.FollowerID != position.NodeID ||
		plan.Primary.NodeID != position.PrimaryID || plan.AvailableCount != 2 || plan.AvailableBytes != 2*healthy.Size ||
		len(plan.Entries) != len(page.Findings.Items) || probes.Load() != 1 || pages.Load() != 1 || transfers.Load() != 0 {
		t.Fatal(out.String(), probes.Load(), pages.Load(), transfers.Load(), err)
	}
	expected := map[string]string{
		healthy.ID: "available", replaced.ID: "superseded", missing.ID: "missing_payload", short.ID: "wrong_size",
		old.SHA256: "no_retained_reference", healthy.SHA256: "available",
		replacedPart.Object.ID: "superseded", closedPart.Object.ID: "upload_closed",
	}
	for i, entry := range plan.Entries {
		if entry.FindingID != page.Findings.Items[i].ID || string(entry.Status) != expected[entry.Target.BlobID] {
			t.Fatal("unexpected availability verdict", entry)
		}
		delete(expected, entry.Target.BlobID)
	}
	if len(expected) != 0 {
		t.Fatal("missing verdicts", expected)
	}
	eligible, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var findings []objectnode.ScrubFindingView
	if err := json.Unmarshal(eligible, &findings); err != nil || len(findings) != 2 {
		t.Fatal(string(eligible), err)
	}
	for _, finding := range findings {
		if finding.Target.BlobID != healthy.ID && finding.Target.BlobID != healthy.SHA256 {
			t.Fatal("export included an unavailable payload", finding)
		}
	}
	bundle := filepath.Join(f.dir, "eligible-bundle")
	prepare := []string{"prepare-scrub-repair-batch", "--source", server.URL, "--findings-file", output, "--bundle", bundle}
	healthyPath := catalogPath(primaryRoot, healthy)
	if err := os.WriteFile(healthyPath, bytes.Repeat([]byte("x"), int(healthy.Size)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), prepare, io.Discard); !errors.Is(err, objectnode.ErrDigest) {
		t.Fatal("preparation trusted corrupt bytes after planning", err)
	}
	if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("corrupt source payload published a bundle", err)
	}
	if err := os.WriteFile(healthyPath, []byte(healthy.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), prepare, io.Discard); err != nil {
		t.Fatal("eligible subset did not prepare", err)
	}
}
