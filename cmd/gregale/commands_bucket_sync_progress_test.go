package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type bucketSyncProgressRecords chan bucketSyncProgressEvent

func (records bucketSyncProgressRecords) Write(data []byte) (int, error) {
	var event bucketSyncProgressEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return 0, err
	}
	records <- event
	return len(data), nil
}

func (records bucketSyncProgressRecords) expect(t *testing.T, ctx context.Context, kind, phase string, confirmed, committed int64) {
	t.Helper()
	for {
		select {
		case event := <-records:
			if event.Type != "bucket_sync_progress" || event.SchemaVersion != 1 || event.TotalFiles != 1 ||
				len(event.Files) != 1 || event.TotalBytes != 5 {
				t.Fatalf("invalid progress record: %+v", event)
			}
			if event.Event == kind && event.Files[phase] == 1 &&
				event.ConfirmedBytes == confirmed && event.CommittedBytes == committed {
				return
			}
			if event.Event != "update" || event.ConfirmedBytes > confirmed || event.CommittedBytes > committed {
				t.Fatalf("unexpected progress while waiting for %s/%s: %+v", kind, phase, event)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for progress %s/%s: %v", kind, phase, ctx.Err())
		}
	}
}

func TestBucketSyncLiveProgressAndResume(t *testing.T) {
	const key, body, partSize = "data.bin", "abcde", 3
	const catalog = "/v1/apps/demo/buckets"
	bucket := uuid.NewString()
	bucketPath := catalog + "/" + bucket
	collection := bucketPath + "/multipart-uploads"
	session := api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: key, SizeBytes: int64(len(body)), PartSizeBytes: partSize, PartCount: 2,
		State: "active", IfNoneMatch: "*", ContentType: "application/octet-stream", ExpiresAt: time.Now().Add(time.Hour),
	}
	upload := collection + "/" + session.ID
	etags := [2]string{`"part-1"`, `"part-2"`}
	var puts [2]atomic.Int32
	var creates, secondSigns atomic.Int32
	firstWaiting, partTwoReady, completeReady := make(chan struct{}), make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	waitFor := func(r *http.Request, ready <-chan struct{}) bool {
		select {
		case <-r.Context().Done():
			return false
		case <-ctx.Done():
			return false
		case <-ready:
			return true
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			_ = enc.Encode(api.BucketObjectPage{Items: []api.BucketObject{}})
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			_ = enc.Encode(api.ObjectBucketList{
				Enabled: true, MaxSinglePutBytes: partSize, MaxPartBytes: partSize, MaxUploadBytes: 32,
				Items: []api.ObjectBucket{{ID: bucket, ConditionalMultipart: true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == collection:
			creates.Add(1)
			_ = enc.Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload:
			_ = enc.Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload+"/parts":
			_ = enc.Encode(api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{
				{PartNumber: 1, SizeBytes: partSize, ETag: etags[0]},
			}})
		case r.Method == http.MethodPost && r.URL.Path == upload+"/parts/1/signed-url":
			_ = enc.Encode(api.ObjectSignedRequest{URL: "http://" + r.Host + "/put/1", Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute)})
		case r.Method == http.MethodPost && r.URL.Path == upload+"/parts/2/signed-url":
			_, _ = io.Copy(io.Discard, r.Body)
			if secondSigns.Add(1) == 1 {
				close(firstWaiting)
				waitFor(r, nil)
				return
			}
			if waitFor(r, partTwoReady) {
				_ = enc.Encode(api.ObjectSignedRequest{URL: "http://" + r.Host + "/put/2", Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute)})
			}
		case r.Method == http.MethodPut && (r.URL.Path == "/put/1" || r.URL.Path == "/put/2"):
			i, want := 0, body[:partSize]
			if r.URL.Path == "/put/2" {
				i, want = 1, body[partSize:]
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != want {
				t.Errorf("unexpected part body %q: %v", data, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			puts[i].Add(1)
			w.Header().Set("ETag", etags[i])
		case r.Method == http.MethodPost && r.URL.Path == upload+"/complete":
			var req api.CompleteObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Parts) != 2 ||
				req.Parts[0].ETag != etags[0] || req.Parts[1].ETag != etags[1] {
				t.Errorf("unexpected completion request %+v: %v", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if waitFor(r, completeReady) {
				done := session
				done.State, done.ETag = "completed", `"stored"`
				_ = enc.Encode(done)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer func() { cancel(); server.Close() }()

	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-progress-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, key), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	previousOut, previousErr := osStdout, osStderr
	osStdout = &stdout
	t.Cleanup(func() { osStdout, osStderr = previousOut, previousErr })
	planPath := filepath.Join(t.TempDir(), "plan.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, source, "--out", planPath, "--json"}); code != 0 {
		t.Fatalf("plan exited %d: %s", code, stdout.String())
	}
	plan, digest, err := readSavedBucketSyncPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}

	initial := make(bucketSyncProgressRecords, 16)
	applyCtx, interrupt := context.WithCancel(ctx)
	initialDone := make(chan struct{})
	var firstReport bucketSyncApplyReport
	var firstErr error
	go func() {
		defer close(initialDone)
		progress := newBucketSyncProgress(initial, listExportProgressNDJSON, plan.Entries)
		firstReport, firstErr = applyBucketSync(applyCtx, api.NewClient(server.URL, "sync-progress-fixture-token"),
			plan, digest, bucketSyncApplyOptions{parallel: 1, stagingLimit: partSize, streamMultipart: true}, progress)
	}()
	defer func() { interrupt(); <-initialDone }()
	initial.expect(t, ctx, "start", "queued", 0, 0)
	initial.expect(t, ctx, "update", "uploading", partSize, 0)
	select {
	case <-firstWaiting:
	case <-ctx.Done():
		t.Fatal("first apply did not reach the second part")
	}
	interrupt()
	<-initialDone
	initial.expect(t, ctx, "stopped", "pending", partSize, 0)
	if firstErr != nil || len(firstReport.Entries) != 1 || !firstReport.Entries[0].Resumable {
		t.Fatalf("interrupted apply did not preserve the multipart upload: %+v, %v", firstReport, firstErr)
	}

	stdout.Reset()
	resumed := make(bucketSyncProgressRecords, 16)
	osStderr = resumed
	resumedDone := make(chan struct{})
	var exitCode int
	go func() {
		defer close(resumedDone)
		exitCode = run([]string{"bucket", "sync", "apply", planPath, "--confirm", "--resume", "--progress", "ndjson", "--json"})
	}()
	defer func() { cancel(); <-resumedDone }()
	resumed.expect(t, ctx, "start", "queued", 0, 0)
	resumed.expect(t, ctx, "update", "uploading", partSize, 0)
	close(partTwoReady)
	resumed.expect(t, ctx, "update", "committing", int64(len(body)), 0)
	close(completeReady)
	<-resumedDone
	resumed.expect(t, ctx, "finished", "completed", int64(len(body)), int64(len(body)))
	var report bucketSyncApplyReport
	err = json.Unmarshal(stdout.Bytes(), &report)
	if exitCode != 0 || err != nil || len(report.Entries) != 1 || report.Entries[0].Status != "completed" ||
		report.Entries[0].UploadID != session.ID {
		t.Fatalf("resume produced an unexpected stdout report (exit %d): %s (%v)", exitCode, stdout.String(), err)
	}
	if creates.Load() != 1 || puts[0].Load() != 1 || puts[1].Load() != 1 {
		t.Fatalf("resume created extra sessions or sent extra parts: sessions=%d, parts=%d/%d", creates.Load(), puts[0].Load(), puts[1].Load())
	}

	stdout.Reset()
	var plain bytes.Buffer
	osStderr = &plain
	if code := run([]string{"bucket", "sync", "apply", planPath, "--confirm", "--resume", "--progress", "plain", "--json"}); code != 0 ||
		!strings.Contains(plain.String(), "Sync finished | files 1 [completed=1] | confirmed 5/5 bytes | committed 5 bytes") ||
		json.Unmarshal(stdout.Bytes(), &report) != nil {
		t.Fatalf("plain progress or final report missing: stderr %q, stdout %q", plain.String(), stdout.String())
	}
}
