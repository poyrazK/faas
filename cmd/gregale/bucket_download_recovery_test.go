package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketDownloadRecoversPublishedFileWhileSourceUnavailable(t *testing.T) {
	const etag, body = `"selected"`, "ab"
	sum := sha256.Sum256([]byte(body))
	part := api.ObjectMultipartDownloadPart{PartNumber: 1, SizeBytes: 2, ChecksumSHA256: base64.StdEncoding.EncodeToString(sum[:])}
	combined, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, []objectchecksum.Part{{Number: 1, Size: 2, Value: part.ChecksumSHA256}})
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		api.WriteProblem(w, &api.Problem{Status: http.StatusServiceUnavailable, Code: "object_storage_unavailable"})
	}))
	defer server.Close()

	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(parent, "download")
	hash := sha256.Sum256([]byte(destination))
	checkpoint := filepath.Join(parent, ".gregale-download-"+hex.EncodeToString(hash[:]))
	if err := os.Mkdir(checkpoint, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	base, err := validateConfigAPIBase(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	options := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 1, path: destination, force: true}
	record := bucketDownloadCheckpoint{Version: bucketDownloadCheckpointVersion,
		Identity: bucketDownloadIdentity{APIBase: base, App: options.app, Bucket: options.bucket, Key: options.key, Destination: destination},
		Plan:     bucketDownloadPlan{ETag: etag, Size: 2, Manifest: &api.ObjectMultipartDownloadChecksum{ChecksumSHA256: combined.Value, Parts: []api.ObjectMultipartDownloadPart{part}}}}
	if err := writeBucketDownloadCheckpoint(root, record); err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkpoint, downloadCheckpointProgress), []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	// Recreate the state after a forced rename publishes the verified stage, before cleanup.
	if err := os.WriteFile(destination, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}

	result, err := resumeBucketDownload(t.Context(), api.NewClient(server.URL, "fixture"), options)
	if err != nil {
		t.Fatalf("already-published download could not finish while its source was unavailable: %v; remote requests=%d", err, requests.Load())
	}
	if result.Status != "completed" || requests.Load() != 0 {
		t.Fatalf("publication was not recovered offline: %+v, remote requests=%d", result, requests.Load())
	}
	if _, err := os.Stat(checkpoint); !os.IsNotExist(err) {
		t.Fatalf("checkpoint was not cleaned up: %v", err)
	}
}

func TestBucketDownloadResumeLockCoversCaseAliases(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "report")
	alias := filepath.Join(dir, "Report")
	if err := os.WriteFile(dst, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	originalInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	aliasInfo, err := os.Stat(alias)
	if os.IsNotExist(err) || err == nil && !os.SameFile(originalInfo, aliasInfo) {
		t.Skip("fixture needs a case-insensitive filesystem")
	}
	if err != nil {
		t.Fatal(err)
	}
	firstReached, finishFirst := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(firstReached)
			<-finishFirst
			return
		}
		api.WriteProblem(w, &api.Problem{Status: http.StatusServiceUnavailable, Code: "object_storage_unavailable"})
	}))
	defer server.Close()
	client := api.NewClient(server.URL, "fixture")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	first := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 1, path: dst, force: true}
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, _ = resumeBucketDownload(ctx, client, first)
	}()
	defer func() {
		close(finishFirst)
		cancel()
		<-firstDone
	}()
	select {
	case <-firstReached:
	case <-firstDone:
		t.Fatal("first invocation stopped before holding its download lock")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := first
	second.path = alias
	_, err = resumeBucketDownload(ctx, client, second)
	if err == nil || !strings.Contains(err.Error(), "locked by another Gregale process") || requests.Load() != 1 {
		t.Fatalf("case alias did not share the existing file's download lock: %v; remote requests=%d", err, requests.Load())
	}
}
