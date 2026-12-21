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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

type repairCheckpointFixture struct {
	replicaRepairFixture
	upload   objectnode.MultipartUpload
	partBody string
	findings map[string]objectnode.ScrubFindingView
}

func newRepairCheckpointFixture(t *testing.T) repairCheckpointFixture {
	t.Helper()
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket = "test-bucket"
	partBody := strings.Repeat("p", int(api.ObjectNodeReplicationChunkBytes)+513)
	upload, err := f.primary.CreateMultipart(bucket, "checkpoint-part", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := f.primary.UploadPart(t.Context(), bucket, upload.Key, upload.ID, 1, strings.NewReader(partBody), int64(len(partBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	object, err := f.primary.Put(t.Context(), bucket, "checkpoint-object", strings.NewReader("object"), 6, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f.catchUp(t, f.follower)
	for _, path := range []string{
		filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data"),
		filepath.Join(f.follower, "replication", "blobs", part.Object.SHA256+".data"),
		filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
			"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(object.Key))), object.ID+".data"),
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	report, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{IncludeParts: true, MaxBytes: int64(4 * len(partBody))})
	if err != nil || report.Status.State != "complete" || report.Status.Failures != 3 {
		t.Fatal(report, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != 3 {
		t.Fatal(page, err)
	}
	findings := make(map[string]objectnode.ScrubFindingView)
	for _, item := range page.Findings.Items {
		findings[item.Target.Kind] = item
	}
	return repairCheckpointFixture{replicaRepairFixture: f, upload: upload, partBody: partBody, findings: findings}
}

type repairCheckpointRequest struct {
	operation, offset string
}

func (f repairCheckpointFixture) interruptRepairRange(t *testing.T, operation string) (string, func() []repairCheckpointRequest, *atomic.Int64) {
	t.Helper()
	var interrupted atomic.Bool
	var calls atomic.Int64
	var transferMu sync.Mutex
	var transfers []repairCheckpointRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		response := httptest.NewRecorder()
		f.handler.ServeHTTP(response, r)
		kind := r.URL.Query().Get(objectnode.ReplicationQuery)
		offset := response.Header().Get("X-Gregale-Replication-Offset")
		data := response.Body.Bytes()
		if response.Code == http.StatusOK && offset != "" {
			transferMu.Lock()
			transfers = append(transfers, repairCheckpointRequest{operation: kind, offset: offset})
			transferMu.Unlock()
			if kind == operation && offset == strconv.FormatInt(api.ObjectNodeReplicationChunkBytes, 10) && !interrupted.Swap(true) {
				data = data[:len(data)/2]
			}
		}
		for key, values := range response.Header() {
			w.Header()[key] = values
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []repairCheckpointRequest {
		transferMu.Lock()
		defer transferMu.Unlock()
		return slices.Clone(transfers)
	}, &calls
}

func (f repairCheckpointFixture) checkpointArgs(t *testing.T, source string, kinds ...string) ([]string, string, string) {
	t.Helper()
	items := make([]objectnode.ScrubFindingView, 0, len(kinds))
	for _, kind := range kinds {
		items = append(items, f.findings[kind])
	}
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(f.dir, "findings.json")
	if err := os.WriteFile(export, data, 0o600); err != nil {
		t.Fatal(err)
	}
	checkpoint, bundle := filepath.Join(f.dir, "checkpoint"), filepath.Join(f.dir, "bundle")
	return []string{"prepare-scrub-repair-batch", "--source", source, "--findings-file", export,
		"--bundle", bundle, "--checkpoint-dir", checkpoint}, checkpoint, bundle
}

func TestLiveRepairCheckpointResumesVerifiedRanges(t *testing.T) {
	f := newRepairCheckpointFixture(t)
	source, transfers, calls := f.interruptRepairRange(t, objectnode.ReplicationRepairObjects)
	args, checkpoint, bundle := f.checkpointArgs(t, source, "object", "part", "journal_blob")
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("expected the first preparation to stop mid-range", err)
	}
	if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("interrupted transfer published a bundle", err)
	}
	before := transfers()
	if len(before) != 3 || before[0].offset != "0" || before[1].offset != "0" ||
		before[2].offset != strconv.FormatInt(api.ObjectNodeReplicationChunkBytes, 10) {
		t.Fatal("unexpected initial transfers", before)
	}
	wrongDestination := slices.Clone(args)
	wrongDestination[slices.Index(wrongDestination, "--bundle")+1] = bundle + "-other"
	if err := run(t.Context(), wrongDestination, io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a different bundle destination", err)
	}
	wrongSelection := slices.Clone(args)
	otherFindings := filepath.Join(f.dir, "other-findings.json")
	data, err := json.Marshal([]objectnode.ScrubFindingView{f.findings["part"]})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherFindings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	wrongSelection[slices.Index(wrongSelection, "--findings-file")+1] = otherFindings
	if err := run(t.Context(), wrongSelection, io.Discard); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("accepted a different finding selection", err)
	}
	partial := filepath.Join(checkpoint, "payloads", f.findings["part"].ID+".data")
	staged, err := os.ReadFile(partial)
	if err != nil || len(staged) <= int(api.ObjectNodeReplicationChunkBytes) {
		t.Fatal("expected the incomplete range tail to remain staged", len(staged), err)
	}
	rewritePrefix := func(value byte) {
		t.Helper()
		staged[0] = value
		if err := os.WriteFile(partial, staged, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rewritePrefix('x')
	if err := run(t.Context(), args, io.Discard); !errors.Is(err, objectnode.ErrDigest) || !slices.Equal(transfers(), before) {
		t.Fatal("reused an edited checkpoint prefix", transfers(), err)
	}
	rewritePrefix('p')
	if _, err := f.primary.Put(t.Context(), f.upload.Bucket, "unrelated", strings.NewReader("write"), 5, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	resumed := transfers()[len(before):]
	want := []repairCheckpointRequest{
		{objectnode.ReplicationRepairObjects, strconv.FormatInt(api.ObjectNodeReplicationChunkBytes, 10)},
		{"blob", "0"},
		{"blob", strconv.FormatInt(api.ObjectNodeReplicationChunkBytes, 10)},
	}
	if !slices.Equal(resumed, want) {
		t.Fatal("retry fetched the wrong ranges", resumed, want)
	}
	totalCalls := calls.Load()
	var retry bytes.Buffer
	if err := run(t.Context(), args, &retry); err != nil || !bytes.Equal(out.Bytes(), retry.Bytes()) || calls.Load() != totalCalls {
		t.Fatal("retry did not recognize its published bundle", retry.String(), err)
	}
	if err := run(t.Context(), []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle, "--apply"}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestLiveRepairCheckpointRejectsChangedSource(t *testing.T) {
	t.Run("replaced part", func(t *testing.T) {
		f := newRepairCheckpointFixture(t)
		source, transfers, _ := f.interruptRepairRange(t, objectnode.ReplicationRepairObjects)
		args, _, bundle := f.checkpointArgs(t, source, "part")
		if err := run(t.Context(), args, io.Discard); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		before := transfers()
		part, err := f.primary.UploadPart(t.Context(), f.upload.Bucket, f.upload.Key, f.upload.ID, 1,
			strings.NewReader(f.partBody), int64(len(f.partBody)), objectnode.PutOptions{})
		if err != nil || part.Object.ID == f.findings["part"].Target.BlobID {
			t.Fatal(part, err)
		}
		if err := run(t.Context(), args, io.Discard); !errors.Is(err, objectnode.ErrPrecondition) || !slices.Equal(transfers(), before) {
			t.Fatal("resumed a superseded part", err)
		}
		if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published a superseded part", err)
		}
	})
	t.Run("pruned journal reference", func(t *testing.T) {
		f := newRepairCheckpointFixture(t)
		source, transfers, _ := f.interruptRepairRange(t, "blob")
		args, _, bundle := f.checkpointArgs(t, source, "journal_blob")
		if err := run(t.Context(), args, io.Discard); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		before := transfers()
		options := objectnode.DefaultCompactionOptions()
		options.TriggerRecords, options.MinFreeBytes = 1, 0
		for range 20 {
			if _, err := f.primary.CompactStep(t.Context(), options); err != nil {
				t.Fatal(err)
			}
		}
		if err := run(t.Context(), args, io.Discard); !errors.Is(err, objectnode.ErrPrecondition) || !strings.Contains(err.Error(), "pruned") ||
			!slices.Equal(transfers(), before) {
			t.Fatal("resumed a pruned journal reference", err)
		}
		if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published a pruned journal payload", err)
		}
	})
}
