package s3gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func replicaDiskFixture(t *testing.T) (*objectnode.Store, *DiskHandler, string, *httptest.Server, *objectnode.HTTPReplicationSource) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "primary")
	store, err := objectnode.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CreateBucket("test-bucket"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.EnableReplication(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	backup, follower := filepath.Join(t.TempDir(), "seed"), filepath.Join(t.TempDir(), "follower")
	if _, err = objectnode.Backup(t.Context(), dir, backup); err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.BootstrapReplica(t.Context(), backup, follower); err != nil {
		t.Fatal(err)
	}
	local, err := objectnode.ReadReplicationStatus(follower)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.ConfigureDurability(t.Context(), dir, objectnode.DurabilityReplica, local.NodeID); err != nil {
		t.Fatal(err)
	}
	store, err = objectnode.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	h, err := NewDiskHandler(DiskConfig{Store: store, AccessKeyID: diskTestCredential, SecretAccessKey: diskTestCredential, Region: "us-east-1", MinFreeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	source, err := objectnode.NewHTTPReplicationSource(server.URL, "us-east-1", diskTestCredential, diskTestCredential)
	if err != nil {
		t.Fatal(err)
	}
	return store, h, follower, server, source
}

func confirmDiskReplica(t *testing.T, follower string, source objectnode.ReplicationSource) objectnode.ReplicationProgress {
	t.Helper()
	for range 100 {
		progress, err := objectnode.CatchUpReplica(t.Context(), follower, source, objectnode.CatchUpOptions{MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes})
		if err != nil {
			t.Fatal(err)
		}
		if progress.CaughtUp {
			return progress
		}
	}
	t.Fatal("replica did not confirm the final position")
	return objectnode.ReplicationProgress{}
}

func signedDurabilityRequest(t *testing.T, ctx context.Context, method, path string, body []byte, headers http.Header) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, "http://node.test"+path, bytes.NewReader(body)).WithContext(ctx)
	r.Header = headers.Clone()
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	digest := sha256.Sum256(body)
	payload := hex.EncodeToString(digest[:])
	r.Header.Set("X-Amz-Content-Sha256", payload)
	if err := v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: diskTestCredential, SecretAccessKey: diskTestCredential}, r, payload, "s3", "us-east-1", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDiskNodeReplicaSuccessWaitsForAppliedConfirmation(t *testing.T) {
	store, _, follower, server, source := replicaDiskFixture(t)
	id := uuid.NewString()
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		_, err := diskClient(server).PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("test-bucket"), Key: aws.String("key"), Body: strings.NewReader("payload"), Metadata: map[string]string{"gregale-upload-receipt": id}})
		done <- err
	}()
	for {
		proof, err := store.Receipt("test-bucket", "key", id)
		if err == nil && proof.Status == objectnode.ReceiptCommitted {
			break
		}
		select {
		case err := <-done:
			t.Fatal("request returned before local publication", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	select {
	case err := <-done:
		t.Fatal("local commit was acknowledged before replication", err)
	default:
	}
	partial, err := objectnode.CatchUpReplica(t.Context(), follower, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 1})
	if err != nil || partial.Local.ReceivedSequence <= partial.Local.AppliedSequence {
		t.Fatal(partial, err)
	}
	select {
	case err := <-done:
		t.Fatal("received bytes released a response", err)
	default:
	}
	progress := confirmDiskReplica(t, follower, source)
	if progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != progress.Local.AppliedSequence {
		t.Fatal(progress)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("confirmation did not release the response")
	}
}

type pausedCommitResponse struct {
	*httptest.ResponseRecorder
	ctx       context.Context
	published chan struct{}
	resume    chan struct{}
	pauseOn   string
	paused    bool
}

func (w *pausedCommitResponse) Header() http.Header {
	header := w.ResponseRecorder.Header()
	// Pause while preparing a later header, before entering the durability wait.
	if !w.paused && header.Get(w.pauseOn) != "" {
		w.paused = true
		close(w.published)
		select {
		case <-w.resume:
		case <-w.ctx.Done():
		}
	}
	return header
}

func startPausedCommitResponse(t *testing.T, h *DiskHandler, req *http.Request) (*pausedCommitResponse, <-chan struct{}) {
	t.Helper()
	return startPausedResponse(t, h, req, "ETag")
}

func startPausedResponse(t *testing.T, h *DiskHandler, req *http.Request, header string) (*pausedCommitResponse, <-chan struct{}) {
	t.Helper()
	w := &pausedCommitResponse{
		ResponseRecorder: httptest.NewRecorder(),
		ctx:              req.Context(), published: make(chan struct{}), resume: make(chan struct{}),
		pauseOn: header,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, req)
	}()
	select {
	case <-w.published:
	case <-done:
		t.Fatal("write finished before pausing the response", w.Code, w.Body.String())
	case <-req.Context().Done():
		t.Fatal("write did not reach publication", req.Context().Err())
	}
	return w, done
}

func waitForCommitResponse(t *testing.T, ctx context.Context, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("response did not finish", ctx.Err())
	}
}

func TestDiskNodePUTWaitsForItsOwnCommit(t *testing.T) {
	for _, mode := range []string{"tracked", "untracked"} {
		t.Run(mode, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			startPUT := func(key, body, receipt string) (*pausedCommitResponse, <-chan struct{}, context.CancelFunc) {
				t.Helper()
				putCtx, stop := context.WithCancel(ctx)
				sum := sha256.Sum256([]byte(body))
				headers := http.Header{"X-Amz-Checksum-Sha256": {base64.StdEncoding.EncodeToString(sum[:])}}
				if receipt != "" {
					headers.Set(objectnode.ReceiptMetadataHeader, receipt)
				}
				request := signedDurabilityRequest(t, putCtx, http.MethodPut, "/test-bucket/"+key, []byte(body), headers)
				w, done := startPausedCommitResponse(t, h, request)
				return w, done, stop
			}
			checkPending := func(w *pausedCommitResponse) {
				t.Helper()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") ||
					w.Header().Get("ETag") != "" || w.Header().Get("X-Amz-Checksum-Sha256") != "" {
					t.Fatal("unconfirmed PUT exposed success", w.Code, w.Header(), w.Body.String())
				}
			}

			var receipt string
			if mode == "tracked" {
				receipt = uuid.NewString()
			}
			first, firstDone, stopFirst := startPUT("first", "first", receipt)
			defer stopFirst()
			firstHead, err := store.ReplicationStatus()
			if err != nil {
				t.Fatal(err)
			}
			second, secondDone, stopSecond := startPUT("second", "second", "")
			defer stopSecond()
			secondHead, err := store.ReplicationStatus()
			if err != nil || secondHead.AppliedSequence <= firstHead.AppliedSequence {
				t.Fatal("the second PUT did not advance the head", secondHead, err)
			}

			local, err := objectnode.ReadReplicationStatus(follower)
			if err != nil {
				t.Fatal(err)
			}
			// Both writes are local before either response enters the gate.
			// Apply only the first PUT's journal records on the follower.
			progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
				MaxEntries: int(firstHead.AppliedSequence - local.AppliedSequence), MaxBytes: api.ObjectNodeReplicationStepBytes,
			})
			if err != nil || progress.CaughtUp || progress.Local.AppliedHash != firstHead.AppliedHash ||
				progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != firstHead.AppliedSequence {
				t.Fatal("expected confirmation through only the first PUT", progress, err)
			}
			close(first.resume)
			waitForCommitResponse(t, ctx, firstDone)
			if first.Code != http.StatusOK || first.Header().Get("ETag") == "" || first.Header().Get("X-Amz-Checksum-Sha256") == "" {
				t.Fatal("the first PUT did not return success", first.Code, first.Header(), first.Body.String())
			}
			stopSecond()
			waitForCommitResponse(t, ctx, secondDone)
			checkPending(second)

			if receipt != "" {
				replay, replayDone, stopReplay := startPUT("first", "first", receipt)
				stopReplay()
				waitForCommitResponse(t, ctx, replayDone)
				checkPending(replay)
				afterReplay, err := store.ReplicationStatus()
				if err != nil || afterReplay.AppliedSequence != secondHead.AppliedSequence || afterReplay.AppliedHash != secondHead.AppliedHash {
					t.Fatal("the receipt replay changed the journal position", afterReplay, err)
				}
			}
		})
	}
}

type pausedReplicaWaitGauge struct {
	prometheus.Gauge
	ctx     context.Context
	started chan struct{}
	resume  chan struct{}
	paused  atomic.Bool
}

func (g *pausedReplicaWaitGauge) Inc() {
	g.Gauge.Inc()
	if g.paused.CompareAndSwap(false, true) {
		close(g.started)
		select {
		case <-g.resume:
		case <-g.ctx.Done():
		}
	}
}

// Pause at the response gate before the store starts waiting for confirmation.
func startPausedReplicaWait(t *testing.T, h *DiskHandler, req *http.Request) (*httptest.ResponseRecorder, <-chan struct{}, chan<- struct{}) {
	t.Helper()
	waiting := &pausedReplicaWaitGauge{
		Gauge: h.metrics.replica.waiting, ctx: req.Context(),
		started: make(chan struct{}), resume: make(chan struct{}),
	}
	h.metrics.replica.waiting = waiting
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(response, req)
	}()
	select {
	case <-waiting.started:
	case <-done:
		t.Fatal("request returned before the replica wait", response.Code, response.Body.String())
	case <-req.Context().Done():
		t.Fatal("request did not reach the replica wait", req.Context().Err())
	}
	return response, done, waiting.resume
}

func checkMultipartListingPending(t *testing.T, ctx context.Context, h *DiskHandler, path, resultElement string) {
	t.Helper()
	pendingCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req := signedDurabilityRequest(t, pendingCtx, http.MethodGet, path, nil, nil)
	response, done, _ := startPausedReplicaWait(t, h, req)
	cancel()
	waitForCommitResponse(t, ctx, done)
	body := response.Body.String()
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(body, "<Code>ReplicaDurabilityPending</Code>") ||
		strings.Contains(body, "<"+resultElement) {
		t.Fatal("the unconfirmed listing exposed a page", response.Code, body)
	}
}

func TestDiskNodeListPartsWaitsForPageSnapshot(t *testing.T) {
	for _, limit := range []int32{0, 1} {
		maxParts := "max-parts=" + strconv.Itoa(int(limit))
		t.Run(maxParts, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket, key = "test-bucket", "part-listing"
			policy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
			upload, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{Checksum: policy})
			if err != nil {
				t.Fatal(err)
			}
			putPart := func(number int32, body string) objectnode.MultipartPart {
				t.Helper()
				digest := sha256.Sum256([]byte(body))
				part, err := store.UploadPart(ctx, bucket, key, upload.ID, number, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{
					ChecksumAlgorithm: policy.Algorithm, Checksum: base64.StdEncoding.EncodeToString(digest[:]),
				})
				if err != nil {
					t.Fatal(err)
				}
				return part
			}
			first := putPart(1, "original")
			second := putPart(2, "tail")
			confirmDiskReplica(t, follower, source)

			path := "/" + bucket + "/" + key + "?uploadId=" + upload.ID + "&" + maxParts
			req := signedDurabilityRequest(t, ctx, http.MethodGet, path, nil, nil)
			opened, done, resume := startPausedReplicaWait(t, h, req)
			putPart(1, "replacement")
			close(resume)
			waitForCommitResponse(t, ctx, done)
			var page listMultipartPartsResult
			if err := xml.Unmarshal(opened.Body.Bytes(), &page); err != nil || opened.Code != http.StatusOK ||
				page.UploadID != upload.ID || page.ChecksumAlgorithm != policy.Algorithm || page.ChecksumType != policy.Type ||
				page.MaxParts != limit || len(page.Parts) != int(limit) || page.IsTruncated != (limit == 1) || page.NextPartNumberMarker != limit {
				t.Fatal("the listing did not return the confirmed part page", opened.Code, opened.Body.String(), err)
			}
			if limit == 1 && (page.Parts[0].PartNumber != first.Number || page.Parts[0].ETag != first.Object.ETag ||
				page.Parts[0].SHA256 != first.Object.Checksum || page.Parts[0].Size != first.Object.Size) {
				t.Fatal("the replacement affected the confirmed part page", opened.Body.String())
			}
			checkMultipartListingPending(t, ctx, h, path, "ListPartsResult")

			if limit == 1 {
				confirmDiskReplica(t, follower, source)
				next := httptest.NewRecorder()
				nextPath := path + "&part-number-marker=" + strconv.Itoa(int(page.NextPartNumberMarker))
				h.ServeHTTP(next, signedDurabilityRequest(t, ctx, http.MethodGet, nextPath, nil, nil))
				var nextPage listMultipartPartsResult
				if err := xml.Unmarshal(next.Body.Bytes(), &nextPage); err != nil || next.Code != http.StatusOK ||
					nextPage.IsTruncated || len(nextPage.Parts) != 1 || nextPage.Parts[0].PartNumber != second.Number ||
					nextPage.Parts[0].ETag != second.Object.ETag {
					t.Fatal("the part number marker did not resume after the confirmed part", next.Code, next.Body.String(), err)
				}
			}
		})
	}
}

func TestDiskNodeListMultipartUploadsWaitsForPageSnapshot(t *testing.T) {
	for _, limit := range []int32{0, 1} {
		maxUploads := "max-uploads=" + strconv.Itoa(int(limit))
		t.Run(maxUploads, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket = "test-bucket"
			createUpload := func(key string) objectnode.MultipartUpload {
				t.Helper()
				upload, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
				if err != nil {
					t.Fatal(err)
				}
				return upload
			}
			first := createUpload("b")
			second := createUpload("c")
			confirmDiskReplica(t, follower, source)

			path := "/" + bucket + "?uploads&" + maxUploads
			req := signedDurabilityRequest(t, ctx, http.MethodGet, path, nil, nil)
			opened, done, resume := startPausedReplicaWait(t, h, req)
			createUpload("a")
			close(resume)
			waitForCommitResponse(t, ctx, done)
			var page listMultipartUploadsResult
			if err := xml.Unmarshal(opened.Body.Bytes(), &page); err != nil || opened.Code != http.StatusOK ||
				page.Bucket != bucket || page.MaxUploads != limit || len(page.Uploads) != int(limit) ||
				page.IsTruncated != (limit == 1) || (page.NextKeyMarker != "") != (limit == 1) ||
				(page.NextUploadMarker != "") != (limit == 1) {
				t.Fatal("the listing did not return the confirmed upload page", opened.Code, opened.Body.String(), err)
			}
			if limit == 1 && (page.Uploads[0].Key != first.Key || page.Uploads[0].UploadID != first.ID ||
				page.NextKeyMarker != first.Key || page.NextUploadMarker != first.ID) {
				t.Fatal("the newer upload affected the confirmed upload page", opened.Body.String())
			}
			checkMultipartListingPending(t, ctx, h, path, "ListMultipartUploadsResult")

			if limit == 1 {
				confirmDiskReplica(t, follower, source)
				next := httptest.NewRecorder()
				nextPath := path + "&key-marker=" + url.QueryEscape(page.NextKeyMarker) + "&upload-id-marker=" + url.QueryEscape(page.NextUploadMarker)
				h.ServeHTTP(next, signedDurabilityRequest(t, ctx, http.MethodGet, nextPath, nil, nil))
				var nextPage listMultipartUploadsResult
				if err := xml.Unmarshal(next.Body.Bytes(), &nextPage); err != nil || next.Code != http.StatusOK ||
					nextPage.IsTruncated || len(nextPage.Uploads) != 1 || nextPage.Uploads[0].Key != second.Key ||
					nextPage.Uploads[0].UploadID != second.ID {
					t.Fatal("the upload markers did not resume after the confirmed upload", next.Code, next.Body.String(), err)
				}
			}
		})
	}
}

func TestDiskNodeListObjectsV2WaitsForPageSnapshot(t *testing.T) {
	for _, limit := range []int32{0, 1} {
		maxKeys := "max-keys=" + strconv.Itoa(int(limit))
		t.Run(maxKeys, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket = "test-bucket"
			path := "/" + bucket + "?list-type=2&" + maxKeys
			for _, key := range []string{"b", "c"} {
				if _, err := store.Put(ctx, bucket, key, strings.NewReader(key), 1, objectnode.PutOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			baseline := confirmDiskReplica(t, follower, source)
			expected, err := store.List(ctx, bucket, objectnode.ListRequest{Limit: limit})
			if err != nil {
				t.Fatal(err)
			}

			req := signedDurabilityRequest(t, ctx, http.MethodGet, path, nil, nil)
			opened, done, resume := startPausedReplicaWait(t, h, req)
			if _, err := store.Put(ctx, bucket, "a", strings.NewReader("a"), 1, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			local, err := store.ReplicationStatus()
			if err != nil || local.AppliedSequence <= baseline.Local.AppliedSequence {
				t.Fatal("the insert did not advance the journal", local, err)
			}
			close(resume)
			waitForCommitResponse(t, ctx, done)
			var first listBucketResult
			if err := xml.Unmarshal(opened.Body.Bytes(), &first); err != nil || opened.Code != http.StatusOK ||
				first.Name != bucket || first.MaxKeys != limit || first.KeyCount != int(limit) ||
				len(first.Contents) != int(limit) || first.IsTruncated != (limit == 1) ||
				first.NextContinuationToken != expected.NextCursor {
				t.Fatal("the listing did not return the confirmed page", opened.Code, opened.Body.String(), err)
			}
			if limit == 1 && (first.Contents[0].Key != "b" || first.NextContinuationToken == "") {
				t.Fatal("the newer key affected the confirmed listing page", opened.Body.String())
			}

			pendingCtx, stop := context.WithCancel(ctx)
			defer stop()
			req = signedDurabilityRequest(t, pendingCtx, http.MethodGet, path, nil, nil)
			pending, pendingDone, _ := startPausedReplicaWait(t, h, req)
			stop()
			waitForCommitResponse(t, ctx, pendingDone)
			body := pending.Body.String()
			if pending.Code != http.StatusServiceUnavailable || !strings.Contains(body, "<Code>ReplicaDurabilityPending</Code>") ||
				strings.Contains(body, "<ListBucketResult") || strings.Contains(body, "<NextContinuationToken>") {
				t.Fatal("the unconfirmed listing exposed a page", pending.Code, body)
			}

			if limit == 1 {
				confirmDiskReplica(t, follower, source)
				next := httptest.NewRecorder()
				nextPath := path + "&continuation-token=" + url.QueryEscape(first.NextContinuationToken)
				h.ServeHTTP(next, signedDurabilityRequest(t, ctx, http.MethodGet, nextPath, nil, nil))
				var page listBucketResult
				if err := xml.Unmarshal(next.Body.Bytes(), &page); err != nil || next.Code != http.StatusOK ||
					page.IsTruncated || page.NextContinuationToken != "" || len(page.Contents) != 1 || page.Contents[0].Key != "c" {
					t.Fatal("the continuation token did not resume after the original key", next.Code, next.Body.String(), err)
				}
			}
		})
	}
}

func TestDiskNodeReadWaitsForOpenedSnapshot(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	const bucket, key, path = "test-bucket", "read-snapshot", "/test-bucket/read-snapshot"
	const original, replacement = "original", "replacement"
	first, err := store.Put(ctx, bucket, key, strings.NewReader(original), int64(len(original)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	baseline := confirmDiskReplica(t, follower, source)

	req := signedDurabilityRequest(t, ctx, http.MethodGet, path, nil, nil)
	opened, done, resume := startPausedReplicaWait(t, h, req)
	second, err := store.Put(ctx, bucket, key, strings.NewReader(replacement), int64(len(replacement)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	local, err := store.ReplicationStatus()
	if err != nil || local.AppliedSequence <= baseline.Local.AppliedSequence || first.ETag == second.ETag {
		t.Fatal("the overwrite did not publish a new object", local, first.ETag, second.ETag, err)
	}
	close(resume)
	waitForCommitResponse(t, ctx, done)
	if opened.Code != http.StatusOK || opened.Header().Get("ETag") != first.ETag || opened.Body.String() != original {
		t.Fatal("the open GET did not return its confirmed snapshot", opened.Code, opened.Header(), opened.Body.String())
	}

	cases := []struct {
		name         string
		method       string
		headers      http.Header
		status       int
		body         string
		contentRange string
	}{
		{name: "get", method: http.MethodGet, status: http.StatusOK, body: replacement},
		{name: "head", method: http.MethodHead, status: http.StatusOK},
		{name: "range", method: http.MethodGet, headers: http.Header{"Range": {"bytes=1-3"}}, status: http.StatusPartialContent, body: "epl", contentRange: "bytes 1-3/11"},
		{name: "not-modified", method: http.MethodGet, headers: http.Header{"If-None-Match": {second.ETag}}, status: http.StatusNotModified},
		{name: "precondition-failed", method: http.MethodGet, headers: http.Header{"If-Match": {first.ETag}}, status: http.StatusPreconditionFailed},
		{name: "unsatisfiable-range", method: http.MethodGet, headers: http.Header{"Range": {"bytes=30-"}}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */11"},
	}
	pendingCtx, stop := context.WithCancel(ctx)
	stop()
	for _, tc := range cases {
		t.Run(tc.name+"/pending", func(t *testing.T) {
			w := httptest.NewRecorder()
			req := signedDurabilityRequest(t, ctx, tc.method, path, nil, tc.headers)
			h.ServeHTTP(w, req.WithContext(pendingCtx))
			body := w.Body.String()
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(body, "<Code>ReplicaDurabilityPending</Code>") ||
				strings.Contains(body, replacement) || w.Header().Get("ETag") != "" ||
				w.Header().Get("Content-Length") != "" || w.Header().Get("Content-Range") != "" || w.Header().Get("Last-Modified") != "" {
				t.Fatal("the unconfirmed read returned an unexpected response", w.Code, w.Header(), body)
			}
		})
	}
	confirmDiskReplica(t, follower, source)
	for _, tc := range cases {
		t.Run(tc.name+"/confirmed", func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signedDurabilityRequest(t, ctx, tc.method, path, nil, tc.headers))
			if w.Code != tc.status || w.Header().Get("Content-Range") != tc.contentRange {
				t.Fatal("the confirmed read returned an unexpected status or range", w.Code, w.Header(), w.Body.String())
			}
			if tc.status != http.StatusRequestedRangeNotSatisfiable && (w.Header().Get("ETag") != second.ETag || w.Body.String() != tc.body) {
				t.Fatal("the confirmed read returned an unexpected representation", w.Header(), w.Body.String())
			}
		})
	}
}

func TestDiskNodeBucketMutationWaitsForItsOwnCommit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		method  string
		status  int
		confirm bool
	}{
		{"create/pending", http.MethodPut, http.StatusOK, false},
		{"create/confirmed", http.MethodPut, http.StatusOK, true},
		{"delete/pending", http.MethodDelete, http.StatusNoContent, false},
		{"delete/confirmed", http.MethodDelete, http.StatusNoContent, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket, path = "mutated-bucket", "/mutated-bucket"
			deleting := tc.method == http.MethodDelete
			bucketHash := sha256.Sum256([]byte(bucket))
			recordPath := "buckets/" + hex.EncodeToString(bucketHash[:])
			if deleting {
				if err := store.CreateBucket(bucket); err != nil {
					t.Fatal(err)
				}
			} else {
				recordPath += "/bucket.json"
			}
			baseline := confirmDiskReplica(t, follower, source)

			mutationCtx, stopMutation := context.WithCancel(ctx)
			defer stopMutation()
			req := signedDurabilityRequest(t, mutationCtx, tc.method, path, nil, nil)
			response, done, resume := startPausedReplicaWait(t, h, req)
			local, err := store.ReplicationStatus()
			if err != nil || local.AppliedSequence != baseline.Local.AppliedSequence+1 {
				t.Fatal("bucket mutation did not publish one journal record", local, err)
			}
			record, err := store.ReplicationEntry(local.StreamID, local.AppliedSequence)
			if err != nil || record.Path != recordPath || record.Remove != deleting {
				t.Fatal("unexpected bucket mutation record", record, err)
			}
			if _, err := store.Put(ctx, "test-bucket", "later", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			head, err := store.ReplicationStatus()
			if err != nil || head.AppliedSequence <= record.Sequence {
				t.Fatal("the later PUT did not advance the journal", head, err)
			}
			checkPending := func(w *httptest.ResponseRecorder) {
				t.Helper()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") {
					t.Fatal("unconfirmed bucket mutation returned an unexpected response", w.Code, w.Body.String())
				}
			}
			if !tc.confirm {
				stopMutation()
				waitForCommitResponse(t, ctx, done)
				checkPending(response)
				return
			}

			progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
				MaxEntries: 1, MaxBytes: api.ObjectNodeReplicationStepBytes,
			})
			if err != nil || progress.CaughtUp || progress.Local.AppliedHash != record.Hash ||
				progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != record.Sequence {
				t.Fatal("expected confirmation through only the bucket record", progress, err)
			}
			close(resume)
			waitForCommitResponse(t, ctx, done)
			if response.Code != tc.status || response.Body.Len() != 0 {
				t.Fatal("confirmed bucket mutation returned an unexpected response", response.Code, response.Body.String())
			}
			if deleting {
				return
			}

			pendingCtx, stop := context.WithCancel(ctx)
			stop()
			replay := httptest.NewRecorder()
			req = signedDurabilityRequest(t, ctx, tc.method, path, nil, nil)
			h.ServeHTTP(replay, req.WithContext(pendingCtx))
			checkPending(replay)
			confirmDiskReplica(t, follower, source)
			replay = httptest.NewRecorder()
			h.ServeHTTP(replay, signedDurabilityRequest(t, ctx, tc.method, path, nil, nil))
			if replay.Code != http.StatusOK || replay.Body.Len() != 0 {
				t.Fatal("repeated bucket creation did not succeed after head confirmation", replay.Code, replay.Body.String())
			}
			afterReplay, err := store.ReplicationStatus()
			if err != nil || afterReplay.AppliedSequence != head.AppliedSequence || afterReplay.AppliedHash != head.AppliedHash {
				t.Fatal("repeated bucket creation changed the journal position", afterReplay, err)
			}
		})
	}
}

func TestDiskNodeDELETEWaitsForItsOwnCommit(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	const bucket, key, path = "test-bucket", "deleted-key", "/test-bucket/deleted-key"
	if _, err := store.Put(ctx, bucket, key, strings.NewReader("original"), 8, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	baseline := confirmDiskReplica(t, follower, source)
	req := signedDurabilityRequest(t, ctx, http.MethodDelete, path, nil, nil)
	deletion, done, resume := startPausedReplicaWait(t, h, req)
	removed, err := store.ReplicationStatus()
	if err != nil || removed.AppliedSequence <= baseline.Local.AppliedSequence {
		t.Fatal("DELETE did not publish a journal record", removed, err)
	}
	record, err := store.ReplicationEntry(removed.StreamID, removed.AppliedSequence)
	if err != nil || !record.Remove {
		t.Fatal("DELETE did not publish a removal", record, err)
	}
	objectDir := filepath.Join(follower, filepath.FromSlash(record.Path))
	if _, err := os.Stat(filepath.Join(objectDir, "current.json")); err != nil {
		t.Fatal("the follower did not have the original object", err)
	}
	if _, err := store.Put(ctx, bucket, "later", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	head, err := store.ReplicationStatus()
	if err != nil || head.AppliedSequence <= removed.AppliedSequence {
		t.Fatal("the later write did not advance the journal", head, err)
	}
	progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
		MaxEntries: int(removed.AppliedSequence - baseline.Local.AppliedSequence), MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || progress.CaughtUp || progress.Local.AppliedHash != removed.AppliedHash ||
		progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != removed.AppliedSequence {
		t.Fatal("expected confirmation through only the removal", progress, err)
	}
	if _, err := os.Lstat(objectDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the follower retained the removed object", err)
	}
	close(resume)
	waitForCommitResponse(t, ctx, done)
	if deletion.Code != http.StatusNoContent || deletion.Body.Len() != 0 {
		t.Fatal("the confirmed DELETE did not return 204", deletion.Code, deletion.Body.String())
	}

	pendingCtx, stop := context.WithCancel(ctx)
	stop()
	retry := httptest.NewRecorder()
	retryRequest := signedDurabilityRequest(t, ctx, http.MethodDelete, path, nil, nil)
	h.ServeHTTP(retry, retryRequest.WithContext(pendingCtx))
	if retry.Code != http.StatusServiceUnavailable || !strings.Contains(retry.Body.String(), "<Code>ReplicaDurabilityPending</Code>") {
		t.Fatal("DELETE of the absent key ignored the unconfirmed head", retry.Code, retry.Body.String())
	}
	afterRetry, err := store.ReplicationStatus()
	if err != nil || afterRetry.AppliedSequence != head.AppliedSequence || afterRetry.AppliedHash != head.AppliedHash {
		t.Fatal("DELETE of the absent key changed the journal", afterRetry, err)
	}
	confirmDiskReplica(t, follower, source)
	retry = httptest.NewRecorder()
	h.ServeHTTP(retry, signedDurabilityRequest(t, ctx, http.MethodDelete, path, nil, nil))
	if retry.Code != http.StatusNoContent || retry.Body.Len() != 0 {
		t.Fatal("DELETE of the absent key did not succeed after head confirmation", retry.Code, retry.Body.String())
	}
}

func TestDiskNodeMultipartInitiationWaitsForItsOwnCommit(t *testing.T) {
	for _, phase := range []string{"pending", "confirmed"} {
		t.Run(phase, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket, key, path = "test-bucket", "new-upload", "/test-bucket/new-upload?uploads"
			baseline := confirmDiskReplica(t, follower, source)
			receiptID := uuid.NewString()
			uploadID := objectmultipart.NativeUploadID(receiptID)
			headers := make(http.Header)
			headers.Set(objectnode.MultipartMetadataHeader, receiptID)
			headers.Set("X-Amz-Checksum-Algorithm", "SHA256")
			headers.Set("X-Amz-Checksum-Type", objectchecksum.Composite)
			checkPending := func(w *httptest.ResponseRecorder) {
				t.Helper()
				body := w.Body.String()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(body, "<Code>ReplicaDurabilityPending</Code>") ||
					strings.Contains(body, "<UploadId>") || w.Header().Get("X-Amz-Checksum-Algorithm") != "" ||
					w.Header().Get("X-Amz-Checksum-Type") != "" {
					t.Fatal("unconfirmed initiation returned an unexpected response", w.Code, w.Header(), body)
				}
			}
			checkUpload := func(w *httptest.ResponseRecorder) {
				t.Helper()
				var result initiateMultipartResult
				if err := xml.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK ||
					result.Bucket != bucket || result.Key != key || result.UploadID != uploadID ||
					w.Header().Get("X-Amz-Checksum-Algorithm") != "SHA256" || w.Header().Get("X-Amz-Checksum-Type") != objectchecksum.Composite {
					t.Fatal("confirmed initiation returned an unexpected response", w.Code, w.Header(), w.Body.String(), err)
				}
			}

			createCtx, stopCreate := context.WithCancel(ctx)
			defer stopCreate()
			req := signedDurabilityRequest(t, createCtx, http.MethodPost, path, nil, headers)
			created, done, resume := startPausedReplicaWait(t, h, req)
			local, err := store.ReplicationStatus()
			if err != nil || local.AppliedSequence != baseline.Local.AppliedSequence+1 {
				t.Fatal("initiation did not publish one session record", local, err)
			}
			session, err := store.ReplicationEntry(local.StreamID, local.AppliedSequence)
			if err != nil || session.Remove || session.Path != "multipart/"+uploadID+"/session.json" {
				t.Fatal("initiation did not publish the expected session", session, err)
			}
			if _, err := store.Put(ctx, bucket, "later", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			head, err := store.ReplicationStatus()
			if err != nil || head.AppliedSequence <= session.Sequence {
				t.Fatal("the later PUT did not advance the journal", head, err)
			}

			if phase == "pending" {
				stopCreate()
				waitForCommitResponse(t, ctx, done)
				checkPending(created)
			} else {
				progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
					MaxEntries: 1, MaxBytes: api.ObjectNodeReplicationStepBytes,
				})
				if err != nil || progress.CaughtUp || progress.Local.AppliedHash != session.Hash ||
					progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != session.Sequence {
					t.Fatal("expected confirmation through only the new session", progress, err)
				}
				close(resume)
				waitForCommitResponse(t, ctx, done)
				checkUpload(created)
			}

			pendingCtx, stop := context.WithCancel(ctx)
			stop()
			replay := httptest.NewRecorder()
			req = signedDurabilityRequest(t, ctx, http.MethodPost, path, nil, headers)
			h.ServeHTTP(replay, req.WithContext(pendingCtx))
			checkPending(replay)
			confirmDiskReplica(t, follower, source)
			replay = httptest.NewRecorder()
			h.ServeHTTP(replay, signedDurabilityRequest(t, ctx, http.MethodPost, path, nil, headers))
			checkUpload(replay)
			afterReplay, err := store.ReplicationStatus()
			if err != nil || afterReplay.AppliedSequence != head.AppliedSequence || afterReplay.AppliedHash != head.AppliedHash {
				t.Fatal("initiation replay changed the journal position", afterReplay, err)
			}
		})
	}
}

func TestDiskNodeMultipartAbortWaitsForItsOwnCommit(t *testing.T) {
	for _, phase := range []string{"session", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			store, h, follower, _, source := replicaDiskFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			const bucket, key = "test-bucket", "aborted-upload"
			u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("part"), 4, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			baseline := confirmDiskReplica(t, follower, source)
			partsPath := "multipart/" + u.ID + "/parts"
			followerParts := filepath.Join(follower, filepath.FromSlash(partsPath))
			if parts, err := os.ReadDir(followerParts); err != nil || len(parts) == 0 {
				t.Fatal("the follower did not have uploaded parts", err)
			}

			path := "/" + bucket + "/" + key + "?uploadId=" + u.ID
			abortCtx, stopAbort := context.WithCancel(ctx)
			defer stopAbort()
			req := signedDurabilityRequest(t, abortCtx, http.MethodDelete, path, nil, nil)
			abort, done, resume := startPausedReplicaWait(t, h, req)
			local, err := store.ReplicationStatus()
			if err != nil || local.AppliedSequence <= baseline.Local.AppliedSequence+1 {
				t.Fatal("abort did not publish state and cleanup records", local, err)
			}
			cleanup, err := store.ReplicationEntry(local.StreamID, local.AppliedSequence)
			if err != nil || !cleanup.Remove || cleanup.Path != partsPath {
				t.Fatal("abort did not finish with part cleanup", cleanup, err)
			}
			session, err := store.ReplicationEntry(local.StreamID, cleanup.Sequence-1)
			if err != nil || session.Remove || session.Path != "multipart/"+u.ID+"/session.json" {
				t.Fatal("abort did not publish its final session", session, err)
			}
			var aborted objectnode.MultipartUpload
			if err := json.Unmarshal(session.Data, &aborted); err != nil || aborted.Status != "aborted" {
				t.Fatal("expected an aborted session", aborted.Status, err)
			}

			if _, err := store.Put(ctx, bucket, "later", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			head, err := store.ReplicationStatus()
			if err != nil || head.AppliedSequence <= cleanup.Sequence {
				t.Fatal("the later PUT did not advance the journal", head, err)
			}
			through := cleanup
			if phase == "session" {
				through = session
			}
			progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
				MaxEntries: int(through.Sequence - baseline.Local.AppliedSequence), MaxBytes: api.ObjectNodeReplicationStepBytes,
			})
			if err != nil || progress.CaughtUp || progress.Local.AppliedHash != through.Hash ||
				progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != through.Sequence {
				t.Fatal("unexpected abort confirmation position", progress, err)
			}
			checkPending := func(w *httptest.ResponseRecorder) {
				t.Helper()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") {
					t.Fatal("unconfirmed abort returned an unexpected response", w.Code, w.Body.String())
				}
			}
			if phase == "session" {
				parts, err := os.ReadDir(followerParts)
				if err != nil || len(parts) == 0 {
					t.Fatal("session confirmation unexpectedly removed parts", err)
				}
				stopAbort()
				waitForCommitResponse(t, ctx, done)
				checkPending(abort)
				return
			}
			if _, err := os.Lstat(followerParts); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the follower retained aborted parts", err)
			}
			close(resume)
			waitForCommitResponse(t, ctx, done)
			if abort.Code != http.StatusNoContent || abort.Body.Len() != 0 {
				t.Fatal("the confirmed abort did not return 204", abort.Code, abort.Body.String())
			}

			pendingCtx, stop := context.WithCancel(ctx)
			stop()
			replay := httptest.NewRecorder()
			req = signedDurabilityRequest(t, ctx, http.MethodDelete, path, nil, nil)
			h.ServeHTTP(replay, req.WithContext(pendingCtx))
			checkPending(replay)
			afterReplay, err := store.ReplicationStatus()
			if err != nil || afterReplay.AppliedSequence != head.AppliedSequence || afterReplay.AppliedHash != head.AppliedHash {
				t.Fatal("abort replay changed the journal position", afterReplay, err)
			}
			confirmDiskReplica(t, follower, source)
			replay = httptest.NewRecorder()
			h.ServeHTTP(replay, signedDurabilityRequest(t, ctx, http.MethodDelete, path, nil, nil))
			if replay.Code != http.StatusNoContent || replay.Body.Len() != 0 {
				t.Fatal("abort replay did not succeed after head confirmation", replay.Code, replay.Body.String())
			}
		})
	}
}

func TestDiskNodeMultipartPartWaitsForItsOwnCommit(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	const bucket, key = "test-bucket", "parallel-parts"
	u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{
		Checksum: objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/" + bucket + "/" + key + "?uploadId=" + u.ID
	baseline := confirmDiskReplica(t, follower, source)
	bodies := [2][]byte{bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes)), []byte("tail")}
	var (
		responses [2]*pausedCommitResponse
		done      [2]<-chan struct{}
		checksums [2]string
		heads     [2]objectnode.ReplicationStatus
		stops     [2]context.CancelFunc
	)
	for i, body := range bodies {
		partCtx, stop := context.WithCancel(ctx)
		defer stop()
		stops[i] = stop
		sum := sha256.Sum256(body)
		checksums[i] = base64.StdEncoding.EncodeToString(sum[:])
		headers := http.Header{"X-Amz-Checksum-Sha256": {checksums[i]}}
		req := signedDurabilityRequest(t, partCtx, http.MethodPut, path+"&partNumber="+strconv.Itoa(i+1), body, headers)
		responses[i], done[i] = startPausedCommitResponse(t, h, req)
		heads[i], err = store.ReplicationStatus()
		if err != nil {
			t.Fatal(err)
		}
	}
	if heads[0].AppliedSequence <= baseline.Local.AppliedSequence || heads[1].AppliedSequence <= heads[0].AppliedSequence {
		t.Fatal("the two part uploads did not advance the journal", heads)
	}
	progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
		MaxEntries: int(heads[0].AppliedSequence - baseline.Local.AppliedSequence), MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || progress.CaughtUp || progress.Local.AppliedHash != heads[0].AppliedHash ||
		progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != heads[0].AppliedSequence {
		t.Fatal("expected confirmation through only the first part", progress, err)
	}
	close(responses[0].resume)
	waitForCommitResponse(t, ctx, done[0])
	firstETag := responses[0].Header().Get("ETag")
	if responses[0].Code != http.StatusOK || firstETag == "" || responses[0].Header().Get("X-Amz-Checksum-Sha256") != checksums[0] {
		t.Fatal("the confirmed part did not return its proof", responses[0].Code, responses[0].Header(), responses[0].Body.String())
	}
	stops[1]()
	waitForCommitResponse(t, ctx, done[1])
	if responses[1].Code != http.StatusServiceUnavailable ||
		!strings.Contains(responses[1].Body.String(), "<Code>ReplicaDurabilityPending</Code>") ||
		responses[1].Header().Get("ETag") != "" || responses[1].Header().Get("X-Amz-Checksum-Sha256") != "" {
		t.Fatal("the unconfirmed part exposed its proof", responses[1].Code, responses[1].Header(), responses[1].Body.String())
	}

	confirmDiskReplica(t, follower, source)
	list := httptest.NewRecorder()
	h.ServeHTTP(list, signedDurabilityRequest(t, ctx, http.MethodGet, path, nil, nil))
	var listed listMultipartPartsResult
	if err := xml.Unmarshal(list.Body.Bytes(), &listed); err != nil || list.Code != http.StatusOK || len(listed.Parts) != len(bodies) {
		t.Fatal("cannot recover the confirmed part proofs", list.Code, list.Body.String(), err)
	}
	var request completeMultipartUploadRequest
	for i, part := range listed.Parts {
		if part.PartNumber != int32(i+1) || part.ETag == "" || part.SHA256 != checksums[i] || i == 0 && part.ETag != firstETag {
			t.Fatal("the listing returned an unexpected part proof", part)
		}
		request.Parts = append(request.Parts, completeMultipartPart{
			PartNumber: part.PartNumber, ETag: part.ETag, checksumXML: part.checksumXML,
		})
	}
	manifest, err := xml.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	completion, completed := startPausedCommitResponse(t, h, signedDurabilityRequest(t, ctx, http.MethodPost, path, manifest, nil))
	confirmDiskReplica(t, follower, source)
	close(completion.resume)
	waitForCommitResponse(t, ctx, completed)
	if completion.Code != http.StatusOK || !strings.Contains(completion.Body.String(), "<CompleteMultipartUploadResult") {
		t.Fatal("the confirmed parts did not complete", completion.Code, completion.Body.String())
	}
	get := httptest.NewRecorder()
	h.ServeHTTP(get, signedDurabilityRequest(t, ctx, http.MethodGet, "/"+bucket+"/"+key, nil, nil))
	if get.Code != http.StatusOK || !bytes.Equal(get.Body.Bytes(), bytes.Join(bodies[:], nil)) {
		t.Fatal("the completed object differs from the uploaded parts", get.Code, get.Body.Len())
	}
}

func TestDiskNodeMultipartCompletionWaitsForItsOwnCommit(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	const bucket = "test-bucket"
	for _, phase := range []string{"receipt", "session", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			baseline := confirmDiskReplica(t, follower, source)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			key := "multipart-" + phase
			u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
			if err != nil {
				t.Fatal(err)
			}
			part, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("assembled"), 9, objectnode.PutOptions{})
			if err != nil {
				t.Fatal(err)
			}
			before, err := store.ReplicationStatus()
			if err != nil {
				t.Fatal(err)
			}
			manifest := []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` + part.Object.ETag + `</ETag></Part></CompleteMultipartUpload>`)
			path := "/" + bucket + "/" + key + "?uploadId=" + u.ID
			completeCtx, stopComplete := context.WithCancel(ctx)
			defer stopComplete()
			req := signedDurabilityRequest(t, completeCtx, http.MethodPost, path, manifest, nil)
			completion, completionDone := startPausedCommitResponse(t, h, req)
			completed, err := store.ReplicationStatus()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := store.ReplicationEntries(ctx, completed.StreamID, before.AppliedSequence+1, api.ObjectNodeReplicationBatch)
			if err != nil || len(entries) < 3 {
				t.Fatal("reading completion records", len(entries), err)
			}
			last := entries[len(entries)-1]
			if last.Sequence != completed.AppliedSequence || !last.Remove || last.Path != "multipart/"+u.ID+"/parts" {
				t.Fatal("completion did not finish with part cleanup", last)
			}
			receiptSequence := int64(0)
			for _, entry := range entries {
				if entry.Path == "receipts/"+u.ReceiptID+".json" {
					var receipt struct {
						Status string `json:"status"`
					}
					if err := json.Unmarshal(entry.Data, &receipt); err != nil {
						t.Fatal(err)
					}
					if receipt.Status == objectnode.ReceiptCommitted {
						receiptSequence = entry.Sequence
					}
				}
			}
			session := entries[len(entries)-2]
			if session.Path != "multipart/"+u.ID+"/session.json" || session.Remove ||
				receiptSequence <= before.AppliedSequence || receiptSequence >= session.Sequence {
				t.Fatal("expected a terminal receipt before session settlement and part cleanup", receiptSequence, last.Sequence)
			}
			through := last.Sequence
			switch phase {
			case "receipt":
				through = receiptSequence
			case "session":
				through = session.Sequence
			}

			laterCtx, stopLater := context.WithCancel(ctx)
			defer stopLater()
			laterBody := []byte("later")
			sum := sha256.Sum256(laterBody)
			headers := http.Header{"X-Amz-Checksum-Sha256": {base64.StdEncoding.EncodeToString(sum[:])}}
			laterReq := signedDurabilityRequest(t, laterCtx, http.MethodPut, "/"+bucket+"/later-"+phase, laterBody, headers)
			later, laterDone := startPausedCommitResponse(t, h, laterReq)
			head, err := store.ReplicationStatus()
			if err != nil || head.AppliedSequence <= last.Sequence {
				t.Fatal("the later PUT did not advance the head", head, err)
			}
			progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
				MaxEntries: int(through - baseline.Local.AppliedSequence), MaxBytes: api.ObjectNodeReplicationStepBytes,
			})
			if err != nil || progress.CaughtUp || progress.Local.AppliedSequence != through ||
				progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != through {
				t.Fatal("unexpected confirmation position", progress, err)
			}

			checkPending := func(w *pausedCommitResponse) {
				t.Helper()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") ||
					w.Header().Get("ETag") != "" || strings.Contains(w.Body.String(), "<CompleteMultipartUploadResult") {
					t.Fatal("unconfirmed mutation exposed success", w.Code, w.Header(), w.Body.String())
				}
			}
			stopLater()
			waitForCommitResponse(t, ctx, laterDone)
			checkPending(later)
			if phase != "cleanup" {
				// End the wait at this prefix. A gate targeting an already
				// confirmed receipt or session would return success.
				stopComplete()
				waitForCommitResponse(t, ctx, completionDone)
				checkPending(completion)
				return
			}

			close(completion.resume)
			waitForCommitResponse(t, ctx, completionDone)
			if completion.Code != http.StatusOK || completion.Header().Get("ETag") == "" ||
				!strings.Contains(completion.Body.String(), "<CompleteMultipartUploadResult") {
				t.Fatal("confirmed completion did not return success", completion.Code, completion.Header(), completion.Body.String())
			}
			replayCtx, stopReplay := context.WithCancel(ctx)
			defer stopReplay()
			replayReq := signedDurabilityRequest(t, replayCtx, http.MethodPost, path, manifest, nil)
			replay, replayDone := startPausedCommitResponse(t, h, replayReq)
			stopReplay()
			waitForCommitResponse(t, ctx, replayDone)
			checkPending(replay)
			afterReplay, err := store.ReplicationStatus()
			if err != nil || afterReplay.AppliedSequence != head.AppliedSequence || afterReplay.AppliedHash != head.AppliedHash {
				t.Fatal("completion replay changed the journal position", afterReplay, err)
			}
		})
	}
}

func TestDiskNodeConditionalRejectionWaitsForItsOwnCommit(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	for _, trial := range []struct {
		name      string
		multipart bool
		confirmed bool
	}{
		{name: "put-pending"},
		{name: "put-confirmed", confirmed: true},
		{name: "multipart-pending", multipart: true},
		{name: "multipart-confirmed", multipart: true, confirmed: true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			const bucket, existing = "test-bucket", "original"
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			key := trial.name
			original, err := store.Put(ctx, bucket, key, strings.NewReader(existing), int64(len(existing)), objectnode.PutOptions{})
			if err != nil {
				t.Fatal(err)
			}
			path, method := "/"+bucket+"/"+key, http.MethodPut
			body := []byte("rejected")
			headers := http.Header{"If-None-Match": {"*"}}
			receiptID, uploadID := uuid.NewString(), ""
			readReceipt := store.Receipt
			if trial.multipart {
				u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
				if err != nil {
					t.Fatal(err)
				}
				part, err := store.UploadPart(ctx, bucket, key, u.ID, 1, bytes.NewReader(body), int64(len(body)), objectnode.PutOptions{})
				if err != nil {
					t.Fatal(err)
				}
				path, method = path+"?uploadId="+u.ID, http.MethodPost
				body = []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` + part.Object.ETag + `</ETag></Part></CompleteMultipartUpload>`)
				receiptID, uploadID, readReceipt = u.ReceiptID, u.ID, store.MultipartReceipt
			} else {
				headers.Set(objectnode.ReceiptMetadataHeader, receiptID)
			}
			baseline := confirmDiskReplica(t, follower, source)

			startRejection := func(headers http.Header) (*pausedCommitResponse, <-chan struct{}, context.CancelFunc) {
				t.Helper()
				rejectCtx, stop := context.WithCancel(ctx)
				req := signedDurabilityRequest(t, rejectCtx, method, path, body, headers)
				w, done := startPausedResponse(t, h, req, "Content-Type")
				return w, done, stop
			}
			checkPending := func(w *pausedCommitResponse) {
				t.Helper()
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") ||
					strings.Contains(w.Body.String(), "<Code>PreconditionFailed</Code>") || w.Header().Get("ETag") != "" {
					t.Fatal("unconfirmed outcome exposed a rejection or success", w.Code, w.Header(), w.Body.String())
				}
			}
			rejection, done, stop := startRejection(headers)
			defer stop()
			receipt, err := readReceipt(bucket, key, receiptID)
			if err != nil || receipt.Status != objectnode.ReceiptRejected {
				t.Fatal("missing local rejection receipt", receipt, err)
			}
			rejected, err := store.ReplicationStatus()
			if err != nil || rejected.AppliedSequence <= baseline.Local.AppliedSequence {
				t.Fatal("the rejection did not advance the head", rejected, err)
			}
			last, err := store.ReplicationEntry(rejected.StreamID, rejected.AppliedSequence)
			if err != nil {
				t.Fatal(err)
			}
			if trial.multipart {
				if !last.Remove || last.Path != "multipart/"+uploadID+"/parts" {
					t.Fatal("the rejection did not finish with part cleanup", last)
				}
			} else if last.Path != "receipts/"+receiptID+".json" {
				t.Fatal("the rejection did not finish with its receipt", last)
			}

			if _, err := store.Put(ctx, bucket, "later-"+key, strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
				t.Fatal(err)
			}
			head, err := store.ReplicationStatus()
			if err != nil || head.AppliedSequence <= last.Sequence {
				t.Fatal("the later PUT did not advance the head", head, err)
			}
			through := last.Sequence
			if !trial.confirmed {
				through--
			}
			since := through - baseline.Local.AppliedSequence
			if since > 0 {
				progress, err := objectnode.CatchUpReplica(ctx, follower, source, objectnode.CatchUpOptions{
					MaxEntries: int(since), MaxBytes: api.ObjectNodeReplicationStepBytes,
				})
				if err != nil || progress.CaughtUp || progress.Local.AppliedSequence != through ||
					progress.ConfirmedSequence == nil || *progress.ConfirmedSequence != through {
					t.Fatal("unexpected confirmation position", progress, err)
				}
			}
			if trial.confirmed {
				close(rejection.resume)
			} else {
				stop()
			}
			waitForCommitResponse(t, ctx, done)
			if trial.confirmed {
				if rejection.Code != http.StatusPreconditionFailed || !strings.Contains(rejection.Body.String(), "<Code>PreconditionFailed</Code>") ||
					rejection.Header().Get("ETag") != "" {
					t.Fatal("the confirmed rejection did not return 412", rejection.Code, rejection.Header(), rejection.Body.String())
				}
				replay, replayDone, stopReplay := startRejection(headers)
				stopReplay()
				waitForCommitResponse(t, ctx, replayDone)
				checkPending(replay)
				if !trial.multipart {
					untrackedHeaders := headers.Clone()
					untrackedHeaders.Del(objectnode.ReceiptMetadataHeader)
					untracked, untrackedDone, stopUntracked := startRejection(untrackedHeaders)
					stopUntracked()
					waitForCommitResponse(t, ctx, untrackedDone)
					checkPending(untracked)
				}
				afterReplay, err := store.ReplicationStatus()
				if err != nil || afterReplay.AppliedSequence != head.AppliedSequence || afterReplay.AppliedHash != head.AppliedHash {
					t.Fatal("the replay or untracked failure changed the journal position", afterReplay, err)
				}
			} else {
				checkPending(rejection)
			}
			current, blob, err := store.Get(bucket, key)
			if err != nil {
				t.Fatal("the existing object was lost", err)
			}
			data, err := io.ReadAll(blob)
			_ = blob.Close()
			if err != nil || current.ID != original.ID || current.ETag != original.ETag || string(data) != existing {
				t.Fatal("the rejection changed the existing object", current, string(data), err)
			}
		})
	}
}

func TestDiskNodeReplicaTimeoutKeepsReceiptAndInventoryUncertain(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	id := uuid.NewString()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPut, "/test-bucket/key", []byte("original"), http.Header{objectnode.ReceiptMetadataHeader: {id}}))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "ReplicaDurabilityPending") || w.Header().Get("ETag") != "" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	original, err := store.Receipt("test-bucket", "key", id)
	if err != nil || original.Status != objectnode.ReceiptCommitted {
		t.Fatal("local commit was rolled back", original, err)
	}
	for _, query := range []struct {
		path    string
		headers http.Header
		method  string
	}{
		{"/test-bucket/key", http.Header{objectstorage.OwnedNodeReceiptHeader: {id}}, http.MethodHead},
		{"/test-bucket?gregale-inventory=objects", nil, http.MethodGet},
		{"/test-bucket/key", nil, http.MethodGet},
	} {
		probe, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, signedDurabilityRequest(t, probe, query.method, query.path, nil, query.headers))
		stop()
		if w.Code != 503 || w.Header().Get("ETag") != "" || w.Header().Get("Content-Length") != "" || w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != "" || bytes.Contains(w.Body.Bytes(), []byte("original")) {
			t.Fatal("unconfirmed data/proof escaped", query.path, w.Code, w.Header(), w.Body.String())
		}
	}
	if _, err = store.Put(t.Context(), "test-bucket", "key", strings.NewReader("later"), 5, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	confirmDiskReplica(t, follower, source)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, t.Context(), http.MethodHead, "/test-bucket/key", nil, http.Header{objectstorage.OwnedNodeReceiptHeader: {id}}))
	if w.Code != 200 || w.Header().Get("ETag") != original.Object.ETag || w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != objectnode.ReceiptCommitted {
		t.Fatal("confirmed historical receipt was lost", w.Code, w.Header(), w.Body.String())
	}
	metrics := httptest.NewRecorder()
	h.MetricsHandler().ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, metric := range []string{"faas_object_node_replica_required 1", "faas_object_node_replica_lag_records 0", "faas_object_node_replica_caught_up 1", "faas_object_node_replica_waiting_responses 0"} {
		if !strings.Contains(metrics.Body.String(), metric) {
			t.Fatal("missing durability metric", metric, metrics.Body.String())
		}
	}
	if strings.Contains(metrics.Body.String(), id) {
		t.Fatal("receipt identity leaked into metrics")
	}
}

func TestDiskNodeReceiptWaitsForItsJournalRecord(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	const bucket, key, path = "test-bucket", "key", "/test-bucket/key"
	oldID := uuid.NewString()
	old, err := store.Put(t.Context(), bucket, key, strings.NewReader("first"), 5, objectnode.PutOptions{Receipt: oldID})
	if err != nil {
		t.Fatal(err)
	}
	confirmDiskReplica(t, follower, source)

	// A canceled wait gives an immediate pending response unless the exact
	// receipt or object being checked already has the required confirmation.
	probe := func(headers http.Header) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		req := signedDurabilityRequest(t, t.Context(), http.MethodHead, path, nil, headers)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req.WithContext(ctx))
		return w
	}
	checkPending := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") ||
			w.Header().Get("ETag") != "" || w.Header().Get("Content-Length") != "" ||
			w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != "" || w.Header().Get(objectstorage.OwnedNodeMultipartManifestHeader) != "" {
			t.Fatal("unconfirmed proof or object escaped", w.Code, w.Header(), w.Body.String())
		}
	}
	checkReceipt := func(w *httptest.ResponseRecorder, status, etag string) {
		t.Helper()
		if w.Code != http.StatusOK || w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != status ||
			w.Header().Get("ETag") != etag {
			t.Fatal("unexpected receipt", w.Code, w.Header(), w.Body.String())
		}
	}
	putHeaders := http.Header{objectstorage.OwnedNodeReceiptHeader: {oldID}}
	u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := store.UploadPart(t.Context(), bucket, key, u.ID, 1, strings.NewReader("second"), 6, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assembly := objectnode.MultipartCompletion{Parts: []objectmultipart.Part{{PartNumber: 1, ETag: part.Object.ETag}}}
	current, err := store.CompleteMultipart(t.Context(), bucket, key, u.ID, assembly, nil)
	if err != nil {
		t.Fatal(err)
	}
	multipartHeaders := http.Header{objectstorage.OwnedNodeMultipartReceiptHeader: {u.ReceiptID}}
	checkReceipt(probe(putHeaders), objectnode.ReceiptCommitted, old.ETag)
	checkPending(probe(multipartHeaders))
	checkPending(probe(nil))

	confirmed := confirmDiskReplica(t, follower, source)
	rejectedID := uuid.NewString()
	if _, err := store.Put(t.Context(), bucket, key, strings.NewReader("later"), 5, objectnode.PutOptions{
		Receipt: rejectedID, IfNoneMatch: "*",
	}); !errors.Is(err, objectnode.ErrPrecondition) {
		t.Fatal("expected a rejected receipt", err)
	}
	rejected, err := store.Receipt(bucket, key, rejectedID)
	if err != nil {
		t.Fatal(err)
	}
	rejectedHeaders := http.Header{objectstorage.OwnedNodeReceiptHeader: {rejectedID}}
	checkReceipt(probe(multipartHeaders), objectnode.ReceiptCommitted, current.ETag)
	checkPending(probe(rejectedHeaders))

	options := objectnode.DefaultCompactionOptions()
	options.TriggerRecords = 1
	if _, err := store.CompactStep(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	local, err := store.ReplicationStatus()
	if err != nil || local.BaseSequence != confirmed.Local.AppliedSequence || local.BaseSequence >= local.AppliedSequence {
		t.Fatal("expected the confirmed journal prefix to be compacted", local, err)
	}
	checkPending(probe(putHeaders))
	checkPending(probe(multipartHeaders))

	confirmDiskReplica(t, follower, source)
	if _, err := store.Put(t.Context(), bucket, "unrelated", strings.NewReader("latest"), 6, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	checkReceipt(probe(rejectedHeaders), objectnode.ReceiptRejected, rejected.Object.ETag)
	checkPending(probe(putHeaders))
	confirmDiskReplica(t, follower, source)
	checkReceipt(probe(putHeaders), objectnode.ReceiptCommitted, old.ETag)
	checkReceipt(probe(multipartHeaders), objectnode.ReceiptCommitted, current.ETag)
}

func TestDiskNodeReplicaNegativeReceiptWaitsForConfirmation(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	if _, err := store.Put(t.Context(), "test-bucket", "key", strings.NewReader("prior"), 5, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPut, "/test-bucket/key", []byte("rejected"), http.Header{objectnode.ReceiptMetadataHeader: {id}, "If-None-Match": {"*"}}))
	if w.Code != 503 {
		t.Fatal("unreplicated negative receipt was definitive", w.Code, w.Body.String())
	}
	proof, err := store.Receipt("test-bucket", "key", id)
	if err != nil || proof.Status != objectnode.ReceiptRejected {
		t.Fatal(proof, err)
	}
	confirmDiskReplica(t, follower, source)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, t.Context(), http.MethodHead, "/test-bucket/key", nil, http.Header{objectstorage.OwnedNodeReceiptHeader: {id}}))
	if w.Code != 200 || w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != objectnode.ReceiptRejected {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
}

func TestDiskNodeReplicaConfirmationAuthenticatesBodyAndPolicy(t *testing.T) {
	store, h, follower, server, source := replicaDiskFixture(t)
	local, err := objectnode.ReadReplicationStatus(follower)
	if err != nil {
		t.Fatal(err)
	}
	head, err := source.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	confirmation := objectnode.ReplicaConfirmation{Version: 1, StreamID: head.StreamID, PrimaryID: head.PrimaryID, Epoch: head.Epoch, PolicyID: head.Durability.PolicyID, ReplicaID: local.NodeID, Sequence: head.AppliedSequence, Hash: head.AppliedHash}
	wrong, _ := objectnode.NewHTTPReplicationSource(server.URL, "us-east-1", diskTestCredential, "wrong-secret")
	if _, err = wrong.Confirm(t.Context(), confirmation); err == nil {
		t.Fatal("unsigned confirmation accepted")
	}
	body, err := json.Marshal(confirmation)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"tampered body", "duplicate field", "unknown selector", "unsigned payload"} {
		path, encoded := "/?gregale-replication=confirm", append([]byte(nil), body...)
		if mode == "duplicate field" {
			encoded = bytes.Replace(encoded, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1)
		}
		if mode == "unknown selector" {
			path += "&stream=other"
		}
		r := signedDurabilityRequest(t, t.Context(), http.MethodPost, path, encoded, http.Header{"Content-Type": {"application/json"}})
		if mode == "tampered body" {
			r.Body = io.NopCloser(strings.NewReader(strings.Replace(string(encoded), head.Durability.PolicyID, uuid.NewString(), 1)))
		}
		if mode == "unsigned payload" {
			r.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Fatal("invalid confirmation accepted", mode, w.Code)
		}
	}
	p, _, err := store.DurabilityStatus()
	if err != nil || p.ConfirmedSequence != -1 {
		t.Fatal("rejected reports advanced durability", p, err)
	}
	if _, err = source.Confirm(t.Context(), confirmation); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err = store.WaitForReplica(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDiskNodeMultipartAssemblySlotExhaustionLeavesUploadActive(t *testing.T) {
	store, original, follower, _, source := replicaDiskFixture(t)
	config := original.config
	config.MaxConcurrentWrites = 1
	h, err := NewDiskHandler(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	const bucket, key = "test-bucket", "capacity"
	u, err := store.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := store.UploadPart(ctx, bucket, key, u.ID, 1, strings.NewReader("selected"), 8, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !h.reserve(1) {
		t.Fatal("could not occupy the gateway write slot")
	}
	held := true
	defer func() {
		if held {
			h.release(1)
		}
	}()
	path := "/" + bucket + "/" + key + "?uploadId=" + u.ID
	manifest := []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` + part.Object.ETag + `</ETag></Part></CompleteMultipartUpload>`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, ctx, http.MethodPost, path, manifest, nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>SlowDown</Code>") {
		t.Fatal("completion did not report exhausted assembly capacity", w.Code, w.Body.String())
	}
	current, err := store.MultipartInfo(bucket, key, u.ID)
	if err != nil || current.Status != u.Status || current.Completion != nil {
		t.Fatal("exhausted assembly capacity froze the upload", current, err)
	}
	after, err := store.ReplicationStatus()
	if err != nil || before.AppliedSequence != after.AppliedSequence || before.AppliedHash != after.AppliedHash {
		t.Fatal("exhausted assembly capacity changed the journal", before, after, err)
	}

	h.release(1)
	held = false
	retry, done, resume := startPausedReplicaWait(t, h, signedDurabilityRequest(t, ctx, http.MethodPost, path, manifest, nil))
	confirmDiskReplica(t, follower, source)
	close(resume)
	waitForCommitResponse(t, ctx, done)
	var result completeMultipartResult
	if err := xml.Unmarshal(retry.Body.Bytes(), &result); err != nil || retry.Code != http.StatusOK || result.ETag == "" ||
		result.Bucket != bucket || result.Key != key || h.reserved != 0 || len(h.writes) != 0 {
		t.Fatal("completion did not recover after the write slot was released", retry.Code, retry.Body.String(), h.reserved, err)
	}
}

func TestDiskNodeReplicaMultipartCompletionProofWaits(t *testing.T) {
	store, h, follower, _, source := replicaDiskFixture(t)
	u, err := store.CreateMultipart("test-bucket", "assembled", objectnode.MultipartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	part, err := store.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("selected"), 8, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` + part.Object.ETag + `</ETag></Part></CompleteMultipartUpload>`)
	completePath := "/test-bucket/assembled?uploadId=" + u.ID
	beforeTimeout, err := store.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	// An already-expired request should leave the upload active.
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	w := httptest.NewRecorder()
	request := signedDurabilityRequest(t, t.Context(), http.MethodPost, completePath, manifest, nil)
	h.ServeHTTP(w, request.WithContext(expired))
	stop()
	if w.Code != http.StatusRequestTimeout || !strings.Contains(w.Body.String(), "<Code>RequestTimeout</Code>") || w.Header().Get("ETag") != "" {
		t.Fatal("expired completion returned an unexpected response", w.Code, w.Header(), w.Body.String())
	}
	session, err := store.MultipartInfo(u.Bucket, u.Key, u.ID)
	if err != nil || session.Status != u.Status || session.Completion != nil {
		t.Fatal("expired completion froze the upload", session, err)
	}
	afterTimeout, err := store.ReplicationStatus()
	if err != nil || afterTimeout.AppliedSequence != beforeTimeout.AppliedSequence || afterTimeout.AppliedHash != beforeTimeout.AppliedHash {
		t.Fatal("expired completion advanced the journal", beforeTimeout, afterTimeout, err)
	}
	if _, err := store.MultipartReceipt(u.Bucket, u.Key, u.ReceiptID); !errors.Is(err, objectnode.ErrNoReceipt) {
		t.Fatal("expired completion left a completion receipt", err)
	}
	if _, file, err := store.Get(u.Bucket, u.Key); !errors.Is(err, objectnode.ErrNoObject) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatal("expired completion published an object", err)
	}

	cancelAtReplicaWait := func(method, path string, body []byte, headers http.Header) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := httptest.NewRecorder()
		req := signedDurabilityRequest(t, ctx, method, path, body, headers)
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.ServeHTTP(w, req)
		}()
		// The gauge rises only after the operation has reached the response
		// gate. Cancel there so the test never races local filesystem work.
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		guard := time.NewTimer(30 * time.Second)
		defer guard.Stop()
		for testutil.ToFloat64(h.metrics.replica.waiting) == 0 {
			select {
			case <-done:
				t.Fatalf("%s did not wait for replica confirmation: %d %s", method, w.Code, w.Body.String())
			case <-guard.C:
				t.Fatalf("%s did not reach the replica response gate", method)
			case <-tick.C:
			}
		}
		cancel()
		select {
		case <-done:
		case <-guard.C:
			t.Fatalf("%s did not finish after canceling the replica wait", method)
		}
		return w
	}
	w = cancelAtReplicaWait(http.MethodPost, completePath, manifest, nil)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "<Code>ReplicaDurabilityPending</Code>") || w.Header().Get("ETag") != "" {
		t.Fatal("unreplicated completion acknowledged", w.Code, w.Header(), w.Body.String())
	}
	proof, err := store.MultipartReceipt(u.Bucket, u.Key, u.ReceiptID)
	if err != nil || proof.Status != objectnode.ReceiptCommitted {
		t.Fatal(proof, err)
	}
	probeHeaders := http.Header{objectstorage.OwnedNodeMultipartReceiptHeader: {u.ReceiptID}}
	w = cancelAtReplicaWait(http.MethodHead, "/test-bucket/assembled", nil, probeHeaders)
	if w.Code != 503 || w.Header().Get(objectstorage.OwnedNodeReceiptStatusHeader) != "" {
		t.Fatal("local completion proof escaped", w.Code, w.Header())
	}
	confirmDiskReplica(t, follower, source)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, t.Context(), http.MethodHead, "/test-bucket/assembled", nil, probeHeaders))
	if w.Code != 200 || w.Header().Get("ETag") != proof.Object.ETag || w.Header().Get(objectstorage.OwnedNodeMultipartManifestHeader) != proof.ManifestHash {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	beforeReplay, err := store.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedDurabilityRequest(t, t.Context(), http.MethodPost, completePath, manifest, nil))
	if w.Code != http.StatusOK || w.Header().Get("ETag") != proof.Object.ETag {
		t.Fatal("completion replay did not return the original object", w.Code, w.Header(), w.Body.String())
	}
	replayed, err := store.MultipartReceipt(u.Bucket, u.Key, u.ReceiptID)
	if err != nil || replayed.Object.ID != proof.Object.ID || replayed.ManifestHash != proof.ManifestHash {
		t.Fatal("completion replay changed the receipt", replayed, err)
	}
	afterReplay, err := store.ReplicationStatus()
	if err != nil || afterReplay.AppliedSequence != beforeReplay.AppliedSequence || afterReplay.AppliedHash != beforeReplay.AppliedHash {
		t.Fatal("completion replay changed the journal position", beforeReplay.AppliedSequence, afterReplay.AppliedSequence, err)
	}
	w = cancelAtReplicaWait(http.MethodDelete, "/test-bucket/assembled", nil, nil)
	if w.Code != 503 {
		t.Fatal("unreplicated deletion acknowledged", w.Code, w.Body.String())
	}
	confirmDiskReplica(t, follower, source)
	if err = store.WaitForReplica(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDiskNodeReplicaLostConfirmationResponseIsIdempotent(t *testing.T) {
	store, h, follower, _, _ := replicaDiskFixture(t)
	if _, err := store.Put(t.Context(), "test-bucket", "key", strings.NewReader("durable"), 7, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	var drop atomic.Bool
	drop.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(objectnode.ReplicationQuery) == "confirm" && drop.CompareAndSwap(true, false) {
			recorder := httptest.NewRecorder()
			h.ServeHTTP(recorder, r)
			if recorder.Code != 200 {
				t.Error("confirmation did not persist", recorder.Code, recorder.Body.String())
			}
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = connection.Close()
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer server.Close()
	source, err := objectnode.NewHTTPReplicationSource(server.URL, "us-east-1", diskTestCredential, diskTestCredential)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := objectnode.CatchUpReplica(t.Context(), follower, source, objectnode.CatchUpOptions{MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes})
	if err == nil || progress.Local.AppliedSequence != 1 {
		t.Fatal("lost response did not preserve applied checkpoint", progress, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err = store.WaitForReplica(ctx); err != nil {
		t.Fatal("durable confirmation was forgotten", err)
	}
	retry := confirmDiskReplica(t, follower, source)
	if retry.EntriesApplied != 0 || retry.BytesTransferred != 0 || retry.ConfirmedSequence == nil || *retry.ConfirmedSequence != 1 {
		t.Fatal("confirmation retry replayed data", retry)
	}
}
