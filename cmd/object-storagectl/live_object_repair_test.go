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
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestPrepareScrubRepairBatchFromLivePrimary(t *testing.T) {
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket, key = "test-bucket", "nested/object + %"
	body := strings.Repeat("p", int(api.ObjectNodeReplicationChunkBytes)+513)
	put := func(key, body string) objectnode.Object {
		t.Helper()
		object, err := f.primary.Put(t.Context(), bucket, key, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return object
	}
	object := put(key, body)
	empty := put("empty", "")
	position := f.catchUp(t, f.follower)

	options := objectnode.DefaultCompactionOptions()
	options.TriggerRecords, options.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.source.Head(t.Context())
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal("source did not compact to the follower position", head, err)
	}
	if _, err := f.source.Entry(t.Context(), head.StreamID, 1); !errors.Is(err, objectnode.ErrReplicaReseed) {
		t.Fatal("the original object record is still available", err)
	}
	blobPath := func(directory string, o objectnode.Object) string {
		return filepath.Join(directory, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(o.Key))), o.ID+".data")
	}
	primaryPayload := blobPath(filepath.Join(f.dir, "primary"), object)
	followerPayload, followerEmpty := blobPath(f.follower, object), blobPath(f.follower, empty)
	damaged := []byte(body)
	damaged[len(damaged)-1] = 'x'
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(followerPayload, damaged)
	if err := os.Remove(followerEmpty); err != nil {
		t.Fatal(err)
	}
	if report, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{MaxBytes: int64(4 * len(body))}); err != nil ||
		report.Status.State != "complete" || report.Status.Failures != 2 {
		t.Fatal(report, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 2 {
		t.Fatal(page, err)
	}
	findings, err := json.Marshal(page.Findings.Items)
	if err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(f.dir, "findings.json")
	write(export, findings)
	prepare := func(endpoint, path string, flags ...string) (objectnode.ScrubRepairBatch, error) {
		t.Helper()
		var out bytes.Buffer
		args := []string{"prepare-scrub-repair-batch", "--source", endpoint, "--findings-file", export, "--bundle", path}
		err := run(t.Context(), append(args, flags...), &out)
		var result objectnode.ScrubRepairBatch
		if err != nil {
			if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) || out.Len() != 0 {
				t.Fatal("failed preparation published a batch", path, statErr, out.String(), err)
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
		t.Fatal("accepted a primary from another stream", err)
	}
	if _, err := prepare(f.endpoint, bundleDir, "--max-objects", "1"); !errors.Is(err, objectnode.ErrInvalid) {
		t.Fatal("accepted more than the selected object limit", err)
	}
	write(primaryPayload, damaged)
	if _, err := prepare(f.endpoint, bundleDir); !errors.Is(err, objectnode.ErrDigest) {
		t.Fatal("accepted corrupt source bytes", err)
	}
	write(primaryPayload, []byte(body))
	bundle, err := prepare(f.endpoint, bundleDir)
	if err != nil || bundle.Primary == nil || bundle.Primary.NodeID != head.NodeID ||
		bundle.Primary.AppliedHash != head.AppliedHash || bundle.FollowerID != position.NodeID || len(bundle.Entries) != 2 {
		t.Fatal(bundle, err)
	}
	for _, want := range []string{"ready", "repaired", "already_healthy"} {
		args := []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundleDir}
		if want != "ready" {
			args = append(args, "--apply")
		}
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil {
			t.Fatal(want, err)
		}
		var report objectnode.ScrubRepairBatchReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Passed || report.Primary == nil ||
			*report.Primary != *bundle.Primary || report.Destination == nil || report.Destination.NodeID != position.NodeID || len(report.Entries) != 2 {
			t.Fatal(out.String(), err)
		}
		for _, entry := range report.Entries {
			if entry.Status != want {
				t.Fatal(want, entry)
			}
		}
		expected := []byte(body)
		if want == "ready" {
			expected = damaged
		}
		if contents, err := os.ReadFile(followerPayload); err != nil || !bytes.Equal(contents, expected) {
			t.Fatal("unexpected follower payload after", want, err)
		}
		if info, err := os.Lstat(followerEmpty); want == "ready" && !errors.Is(err, os.ErrNotExist) ||
			want != "ready" && (err != nil || info.Size() != 0) {
			t.Fatal("unexpected empty object after", want, err)
		}
	}
	preflight, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || preflight.Reason != objectnode.ReplicaPreflightFenceRequired || preflight.Verification == nil || preflight.Verification.State != "verified" {
		t.Fatal(preflight, err)
	}

	// Replace the committed object with a new version holding the same bytes
	// after the last range is opened and before the batch's final catalog check.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(objectnode.ReplicationQuery) != objectnode.ReplicationRepairObjects {
			f.handler.ServeHTTP(w, r)
			return
		}
		data, err := io.ReadAll(r.Body)
		var request objectnode.ReplicationRepairRequest
		if err != nil || json.Unmarshal(data, &request) != nil {
			http.Error(w, "invalid test request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		if request.Offset != api.ObjectNodeReplicationChunkBytes {
			f.handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		f.handler.ServeHTTP(response, r)
		replacement, err := f.primary.Put(r.Context(), bucket, key, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
		if err != nil || replacement.ID == object.ID || replacement.SHA256 != object.SHA256 {
			t.Error("could not replace the source object", err)
			http.Error(w, "test overwrite failed", http.StatusInternalServerError)
			return
		}
		for name, values := range response.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	}))
	defer server.Close()
	if _, err := prepare(server.URL, filepath.Join(f.dir, "overwritten-bundle")); !errors.Is(err, objectnode.ErrPrecondition) ||
		!strings.Contains(err.Error(), "recheck source catalog") {
		t.Fatal("prepared a batch after a source version was superseded during transfer", err)
	}
}
