package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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
	second.path = filepath.Join(dir, "unrelated")
	if _, err := resumeBucketDownload(ctx, client, second); requests.Load() != 2 {
		t.Fatalf("unrelated download did not reach the server: %v; remote requests=%d", err, requests.Load())
	}
}

func TestBucketDownloadResumeFindsSavedRevisionThroughAlias(t *testing.T) {
	for _, test := range []struct {
		name, original, alias string
		legacy                bool
		invalidManifest       bool
		truncatedPlan         bool
		mismatchedMarker      bool
	}{
		{name: "legacy case alias", original: "report", alias: "Report", legacy: true},
		{name: "legacy alias with invalid manifest", original: "report", alias: "Report", legacy: true, invalidManifest: true},
		{name: "legacy alias with truncated plan", original: "report", alias: "Report", legacy: true, truncatedPlan: true},
		{name: "registered case alias", original: "report", alias: "Report"},
		{name: "registered alias with mismatched marker", original: "report", alias: "Report", mismatchedMarker: true},
		{name: "Unicode alias", original: "caf\u00e9", alias: "cafe\u0301"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			original, alias := filepath.Join(parent, test.original), filepath.Join(parent, test.alias)
			if err := os.WriteFile(original, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(alias); os.IsNotExist(err) {
				t.Skip("fixture needs a filesystem that aliases these names")
			} else if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(original); err != nil {
				t.Fatal(err)
			}

			const etag = `"original"`
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var request api.ObjectDownloadPlanRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.IfMatch != etag {
					t.Errorf("download plan skipped the saved ETag: %+v, %v", request, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				api.WriteProblem(w, &api.Problem{Status: http.StatusPreconditionFailed, Code: "object_storage_precondition_failed"})
			}))
			defer server.Close()
			checkpoint := filepath.Join(parent, bucketDownloadCheckpointName(original))
			root, lock, err := lockBucketDownloadDirectory(checkpoint, true)
			if err != nil {
				t.Fatal(err)
			}
			if !test.legacy {
				marker := original
				if test.mismatchedMarker {
					marker = filepath.Join(parent, "repOrt")
				}
				if err := registerBucketDownloadDestination(root, marker); err != nil {
					t.Fatal(err)
				}
			}
			record := bucketDownloadCheckpoint{Version: bucketDownloadCheckpointVersion,
				Identity: bucketDownloadIdentity{APIBase: server.URL, App: "demo", Bucket: "bucket", Key: "key", Destination: original},
				Plan:     recoveryTestDownloadPlan(t, etag, "ab")}
			if test.invalidManifest {
				record.Plan.Manifest.ChecksumSHA256 = ""
			}
			if err := writeBucketDownloadCheckpoint(root, record); err != nil {
				t.Fatal(err)
			}
			if test.truncatedPlan {
				data, err := root.ReadFile(downloadCheckpointRecord)
				if err != nil {
					t.Fatal(err)
				}
				beforePlan, _, found := strings.Cut(string(data), `"plan":`)
				if !found {
					t.Fatal("fixture has no plan field")
				}
				if err := root.WriteFile(downloadCheckpointRecord, []byte(beforePlan+`"plan":{`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := root.WriteFile(downloadCheckpointData, []byte("a"), 0600); err != nil {
				t.Fatal(err)
			}
			_ = root.Close()
			_ = lock.Close()

			options := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 1, path: alias}
			_, err = resumeBucketDownload(t.Context(), api.NewClient(server.URL, "fixture"), options)
			switch {
			case test.invalidManifest || test.truncatedPlan:
				if err == nil || !strings.Contains(err.Error(), checkpoint) || requests.Load() != 0 {
					t.Fatalf("resuming through %q did not reject the damaged checkpoint locally: %v; requests=%d", alias, err, requests.Load())
				}
			case !errors.Is(err, errBucketDownloadObjectChanged) || requests.Load() != 1:
				t.Fatalf("resuming through %q got %v and sent %d requests", alias, err, requests.Load())
			}
			if _, err := os.Stat(alias); !os.IsNotExist(err) {
				t.Fatalf("resuming published a changed object: %v", err)
			}
			if _, err := os.Stat(filepath.Join(parent, bucketDownloadCheckpointName(alias))); !os.IsNotExist(err) {
				t.Fatalf("resuming through an alias created another checkpoint: %v", err)
			}
		})
	}
}

func TestBucketDownloadResumeLeavesCallerOwnedLockPathAvailable(t *testing.T) {
	const etag, body = `"selected"`, "ab"
	plan := recoveryTestDownloadPlan(t, etag, body)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/download-plan"):
			_ = json.NewEncoder(w).Encode(api.ObjectDownloadPlan{
				ETag: etag, SizeBytes: plan.Size, Manifest: *plan.Manifest, PartProofs: []string{"proof"}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case strings.HasSuffix(r.URL.Path, "/signed-url"):
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/part", Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.URL.Path == "/part":
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", "2")
			w.Header().Set("Content-Range", "bytes 0-1/2")
			w.Header().Set("X-Amz-Mp-Parts-Count", "1")
			w.Header().Set("X-Amz-Checksum-Sha256", plan.Manifest.Parts[0].ChecksumSHA256)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	callerPath := filepath.Join(dir, ".gregale-transfer-locks")
	options := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 1}
	client := api.NewClient(server.URL, "fixture")
	for _, options.path = range []string{callerPath, filepath.Join(dir, "other")} {
		if _, err := resumeBucketDownload(t.Context(), client, options); err != nil {
			t.Fatalf("download to %s failed: %v", options.path, err)
		}
	}
	if got, err := os.ReadFile(callerPath); err != nil || string(got) != body {
		t.Fatalf("unexpected contents of caller-owned file: %q, %v", got, err)
	}
}

func recoveryTestDownloadPlan(t *testing.T, etag, body string) bucketDownloadPlan {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	digest := base64.StdEncoding.EncodeToString(sum[:])
	part := api.ObjectMultipartDownloadPart{PartNumber: 1, SizeBytes: int64(len(body)), ChecksumSHA256: digest}
	combined, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, []objectchecksum.Part{{Number: 1, Size: part.SizeBytes, Value: digest}})
	if err != nil {
		t.Fatal(err)
	}
	return bucketDownloadPlan{ETag: etag, Size: part.SizeBytes, Manifest: &api.ObjectMultipartDownloadChecksum{ChecksumSHA256: combined.Value, Parts: []api.ObjectMultipartDownloadPart{part}}}
}
