package main

import (
	"bytes"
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
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketSyncReusesPreparationOnlyForUnchangedStage(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("stage ownership and change-time checks require Linux or macOS")
	}
	const body = "saved part"
	sum := sha256.Sum256([]byte(body))
	plan := bucketDownloadPlan{Size: int64(len(body)), Manifest: &api.ObjectMultipartDownloadChecksum{
		Parts: []api.ObjectMultipartDownloadPart{{PartNumber: 1, SizeBytes: int64(len(body)), ChecksumSHA256: base64.StdEncoding.EncodeToString(sum[:])}},
	}}
	file, err := os.CreateTemp(t.TempDir(), "stage")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(body); err != nil {
		t.Fatal(err)
	}
	const layout = "pinned layout"
	saved := bucketSyncEntryCheckpoint{PullStage: filepath.Base(file.Name()), PullParts: &bucketSyncPullParts{Completed: []byte{1}}}
	var progress bucketSyncFileProgress
	first, err := prepareBucketSyncPullStage(t.Context(), file, saved, plan, layout, nil, &progress)
	if err != nil || first.confirmed != int64(len(body)) || first.info == nil {
		t.Fatalf("initial stage verification: %+v (%v)", first, err)
	}
	unchanged, err := prepareBucketSyncPullStage(t.Context(), file, saved, plan, layout, first, &progress)
	if err != nil || unchanged != first {
		t.Fatalf("unchanged verification was not reused: %+v (%v)", unchanged, err)
	}
	// Let filesystems with coarse change times distinguish the two writes.
	time.Sleep(25 * time.Millisecond)
	if _, err := file.WriteAt([]byte("x"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file.Name(), first.info.ModTime(), first.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	changed, err := prepareBucketSyncPullStage(t.Context(), file, saved, plan, layout, first, &progress)
	if err != nil || changed == first || changed.confirmed != 0 || saved.PullParts.Completed[0] != 0 {
		t.Fatalf("changed stage was not reverified: %+v, marks %v (%v)", changed, saved.PullParts.Completed, err)
	}
}

func TestBucketSyncPullFullyStagedChecksRevisionAfterSpaceWait(t *testing.T) {
	t.Run("changed revision", func(t *testing.T) {
		testBucketSyncFullyStagedSpaceWait(t, false, false, false)
	})
	t.Run("temporary planner outage", func(t *testing.T) {
		testBucketSyncFullyStagedSpaceWait(t, true, false, false)
	})
	t.Run("damaged stage with the planner unavailable", func(t *testing.T) {
		testBucketSyncFullyStagedSpaceWait(t, true, true, false)
	})
	t.Run("read-only stage with whole-object fallback", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can open a read-only stage for writing")
		}
		testBucketSyncFullyStagedSpaceWait(t, true, false, true)
	})
}

func testBucketSyncFullyStagedSpaceWait(t *testing.T, unavailable, damaged, readOnly bool) {
	t.Helper()
	const etag, key = `"planned"`, "file"
	payloads := [][]byte{bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes)), []byte("last part")}
	var manifest api.ObjectMultipartDownloadChecksum
	var parts []objectchecksum.Part
	var size int64
	for i, payload := range payloads {
		hash := sha256.Sum256(payload)
		number, length := int32(i+1), int64(len(payload))
		value := base64.StdEncoding.EncodeToString(hash[:])
		parts = append(parts, objectchecksum.Part{Number: number, Size: length, Value: value})
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{PartNumber: number, SizeBytes: length, ChecksumSHA256: value})
		size += length
	}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ChecksumSHA256 = composite.Value
	download := bucketDownloadPlan{ETag: etag, Size: size, Manifest: &manifest}
	encoded, err := json.Marshal(download)
	if err != nil {
		t.Fatal(err)
	}
	layout := sha256.Sum256(encoded)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: size}}
	checkpoint := filepath.Join(t.TempDir(), "checkpoint.json")
	interrupted := bucketSyncPullReplacementPrefix + uuid.NewString()
	const interruptedBytes = 1 << 20
	var plans atomic.Int32
	var wholeReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable && filepath.Base(r.URL.Path) == "signed-url" {
			var req api.ObjectSignRequest
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil ||
				req.Method != http.MethodGet || req.Key != key || req.IfMatch != etag || req.PartNumber != nil {
				t.Errorf("unexpected whole-object request: %+v", req)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if plans.Load() == 2 {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "object_storage_unavailable", "", ""))
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read", Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
				Headers: map[string]string{"If-Match": etag},
			})
			return
		}
		if unavailable && r.URL.Path == "/read" && r.Method == http.MethodGet && r.Header.Get("If-Match") == etag {
			if wholeReads.Add(1) == 3 && damaged {
				current, err := loadBucketSyncEntryCheckpoint(checkpoint, entry)
				if err != nil || current.PullReplacement == "" || current.PullReplacement == interrupted {
					t.Errorf("replacement is untracked before download: %+v (%v)", current, err)
				}
				if _, err := root.Stat(current.PullReplacement); err != nil {
					t.Errorf("checkpoint replacement was not opened: %v", err)
				}
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			for _, payload := range payloads {
				_, _ = w.Write(payload)
			}
			return
		}
		var req api.ObjectDownloadPlanRequest
		if r.Method != http.MethodPost || filepath.Base(r.URL.Path) != "download-plan" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Key != key || req.IfMatch != etag {
			t.Errorf("unexpected request for a fully staged restore: %s %s %+v", r.Method, r.URL.Path, req)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attempt := plans.Add(1)
		switch {
		case unavailable && attempt >= 2:
			api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_download_plan_unavailable", "", ""))
			return
		case !unavailable && attempt == 2:
			api.WriteProblem(w, api.NewProblem(http.StatusPreconditionFailed, "object_storage_precondition_failed", "", ""))
			return
		}
		_ = json.NewEncoder(w).Encode(api.ObjectDownloadPlan{
			ETag: etag, SizeBytes: size, Manifest: manifest, PartProofs: []string{"proof-1", "proof-2"}, ExpiresAt: time.Now().Add(time.Minute),
		})
	}))
	defer server.Close()
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: root.Name(), Direction: "pull"}
	saved := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: key, Path: key, Action: entry.Action, Status: "pending", Resumable: true},
		PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		PullParts: &bucketSyncPullParts{LayoutSHA256: hex.EncodeToString(layout[:]), Completed: []byte{1, 1}},
	}
	if err := root.WriteFile(saved.PullStage, bytes.Join(payloads, nil), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		t.Fatal(err)
	}
	const floor = 1024
	available := uint64(floor + size)
	options := bucketSyncApplyOptions{resume: true, minFreeBytes: floor, spaceProbe: func(*os.Root) (uint64, uint64, error) {
		if _, err := root.Lstat(interrupted); err == nil {
			return 1, available - interruptedBytes, nil
		} else if !os.IsNotExist(err) {
			return 0, 0, err
		}
		return 1, available, nil
	}}
	ctx := t.Context()
	client := api.NewClient(server.URL, "fixture")
	stagePath := filepath.Join(root.Name(), saved.PullStage)
	if readOnly {
		if err := os.Chmod(stagePath, 0400); err != nil {
			t.Fatal(err)
		}
		var row bucketSyncPreflightEntry
		checkBucketSyncStagedParts(ctx, client, plan, entry, root, saved, &row)
		if row.Status != "local_unreadable" {
			t.Fatalf("expected preflight to require a writable stage with a multipart layout: %+v", row)
		}
		if err := os.Chmod(stagePath, 0600); err != nil {
			t.Fatal(err)
		}
		plans.Store(0)
	}
	budget := newBucketSyncStagingBudget(ctx, client, plan.App, options)
	release, err := budget.reserveRestoreSpace(ctx, root, size)
	if err != nil {
		t.Fatal(err)
	}
	available = floor
	var progress bucketSyncFileProgress
	_, err = applyBucketSyncPullEntry(ctx, client, root, plan, entry, checkpoint, saved, options, budget, nil, &progress)
	release()
	var wait bucketSyncRestoreSpaceWait
	if !errors.As(err, &wait) || wait.prepared == nil || wait.prepared.confirmed != size {
		t.Fatalf("expected the fully staged restore to wait for disk admission: %+v (%v)", wait.prepared, err)
	}
	result, err := applyBucketSyncPullEntry(ctx, client, root, plan, entry, checkpoint, saved, options, budget, wait.prepared, &progress)
	if unavailable {
		if err != nil || result.Status != "pending" || !result.Resumable || plans.Load() != 2 {
			t.Fatalf("expected a retryable verification failure: %+v, plans=%d (%v)", result, plans.Load(), err)
		}
		// Retry from the checkpoint without the in-memory layout while the
		// new API host still cannot plan multipart downloads.
		saved, err = loadBucketSyncEntryCheckpoint(checkpoint, entry)
		if err != nil || saved.PullParts == nil {
			t.Fatalf("lost the multipart checkpoint: %+v (%v)", saved, err)
		}
		if staged, err := root.ReadFile(saved.PullStage); err != nil || !bytes.Equal(staged, bytes.Join(payloads, nil)) {
			t.Fatalf("lost the verified stage: %d bytes (%v)", len(staged), err)
		}
		wantPlans, wantReads := int32(3), int32(1)
		if readOnly {
			if err := os.Chmod(stagePath, 0400); err != nil {
				t.Fatal(err)
			}
		}
		if damaged {
			local := bytes.Join(payloads, nil)
			local[len(local)-1] ^= 1
			if err := root.WriteFile(saved.PullStage, local, 0600); err != nil {
				t.Fatal(err)
			}
			result, err = applyBucketSyncPullEntry(ctx, client, root, plan, entry, checkpoint, saved, options, budget, nil, &progress)
			if err != nil || result.Status != "insufficient_space" || !result.Resumable || wholeReads.Load() != 1 {
				t.Fatalf("expected a safe deferral before replacing the stage: %+v, reads=%d (%v)", result, wholeReads.Load(), err)
			}
			if staged, err := root.ReadFile(saved.PullStage); err != nil || !bytes.Equal(staged, local) {
				t.Fatalf("replacement changed the existing stage without enough space: %d bytes (%v)", len(staged), err)
			}
			saved, err = loadBucketSyncEntryCheckpoint(checkpoint, entry)
			if err != nil || saved.PullParts == nil {
				t.Fatalf("replacement lost the retry checkpoint: %+v (%v)", saved, err)
			}
			// Model a prior process that stopped after writing to its replacement.
			saved.PullReplacement = interrupted
			if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
				t.Fatal(err)
			}
			if err := root.WriteFile(interrupted, local[:interruptedBytes], 0600); err != nil {
				t.Fatal(err)
			}
			saved, err = loadBucketSyncEntryCheckpoint(checkpoint, entry)
			if err != nil {
				t.Fatal(err)
			}
			available = uint64(floor + size)
			wantPlans, wantReads = 4, 3
		}
		result, err = applyBucketSyncPullEntry(ctx, client, root, plan, entry, checkpoint, saved, options, budget, nil, &progress)
		if err != nil || result.Status != "completed" || plans.Load() != wantPlans || wholeReads.Load() != wantReads {
			t.Fatalf("expected to publish through the guarded GET: %+v, plans=%d, reads=%d (%v)", result, plans.Load(), wholeReads.Load(), err)
		}
		if content, err := root.ReadFile(key); err != nil || !bytes.Equal(content, bytes.Join(payloads, nil)) {
			t.Fatalf("unexpected published contents: %d bytes (%v)", len(content), err)
		}
		if files, err := os.ReadDir(root.Name()); err != nil || len(files) != 1 || files[0].Name() != key {
			t.Fatalf("restore left staging files: %v (%v)", files, err)
		}
		completed, err := loadBucketSyncEntryCheckpoint(checkpoint, entry)
		if err != nil || completed.PullReplacement != "" {
			t.Fatalf("completed restore retained its replacement receipt: %+v (%v)", completed, err)
		}
		return
	}
	if err != nil || result.Status != "conflict" || plans.Load() != 2 {
		t.Fatalf("expected conflict after revalidating the pinned layout: %+v, plans=%d (%v)", result, plans.Load(), err)
	}
	for _, name := range []string{key, saved.PullStage} {
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("conflicting restore left %q on disk: %v", name, err)
		}
	}
}

func TestBucketSyncPullChecksAdvertisedWholeObjectChecksum(t *testing.T) {
	const key, etag, expected = "file", `"planned"`, "right"
	digest := sha256.Sum256([]byte(expected))
	for _, tc := range []struct {
		name, body string
		want       string
	}{
		{name: "matching", body: expected, want: "completed"},
		{name: "mismatch", body: "wrong", want: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if filepath.Base(r.URL.Path) == "signed-url" {
					var req api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.IfMatch != etag || req.ChecksumMode != "ENABLED" {
						t.Errorf("unexpected signing request: %+v (%v)", req, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
						URL: "http://" + r.Host + "/read", Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
						Headers: map[string]string{"If-Match": etag},
					})
					return
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("X-Amz-Checksum-Type", objectchecksum.FullObject)
				w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(digest[:]))
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: int64(len(expected))}}
			plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: root.Name(), Direction: "pull"}
			checkpoint := filepath.Join(t.TempDir(), "checkpoint.json")
			client := api.NewClient(server.URL, "fixture")
			result, err := applyBucketSyncPullEntry(t.Context(), client, root, plan, entry, checkpoint,
				bucketSyncEntryCheckpoint{}, bucketSyncApplyOptions{}, nil, nil, &bucketSyncFileProgress{})
			if err != nil || result.Status != tc.want {
				t.Fatalf("unexpected restore outcome: %+v (%v)", result, err)
			}
			body, err := root.ReadFile(key)
			if tc.want == "completed" && (err != nil || string(body) != expected) ||
				tc.want == "failed" && !os.IsNotExist(err) {
				t.Fatalf("unexpected published data: %q (%v)", body, err)
			}
		})
	}
}

func TestBucketSyncPullResumesWithinPart(t *testing.T) {
	const mib = 1 << 20
	for _, scenario := range []struct {
		name          string
		partSize      int64
		interruptedAt int64
		savedOffset   int64
		corrupt       bool
	}{
		{name: "resume at 256 MiB", partSize: 512 * mib, interruptedAt: 300 * mib, savedOffset: 256 * mib},
		{name: "restart a corrupt prefix", partSize: 65 * mib, interruptedAt: 64*mib + 4096, savedOffset: 64 * mib, corrupt: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const tag, key = `"reviewed"`, "large.bin"
			bucket := uuid.NewString()
			bucketPath := "/v1/apps/demo/buckets/" + bucket
			size := scenario.partSize + 1
			zeroDigest := func(size int64) []byte {
				t.Helper()
				hash := sha256.New()
				if _, err := io.CopyN(hash, bucketSyncZeroReader{}, size); err != nil {
					t.Fatal(err)
				}
				return hash.Sum(nil)
			}
			manifest := api.ObjectMultipartDownloadChecksum{}
			var parts []objectchecksum.Part
			for i, partSize := range []int64{scenario.partSize, 1} {
				part := api.ObjectMultipartDownloadPart{
					PartNumber: int32(i + 1), SizeBytes: partSize, ChecksumSHA256: base64.StdEncoding.EncodeToString(zeroDigest(partSize)),
				}
				manifest.Parts = append(manifest.Parts, part)
				parts = append(parts, objectchecksum.Part{Number: part.PartNumber, Size: part.SizeBytes, Value: part.ChecksumSHA256})
			}
			composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
			if err != nil {
				t.Fatal(err)
			}
			manifest.ChecksumSHA256 = composite.Value
			partOffsets := []int64{0, scenario.partSize}
			var readsMu sync.Mutex
			var reads []int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				encoder := json.NewEncoder(w)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets":
					writeBucketSyncVerifiedCatalog(w, bucket)
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/objects/sync-head":
					target := api.ObjectSyncHeadTarget{Key: key}
					_ = encoder.Encode(api.ObjectSyncHeadBatch{Entries: []api.ObjectSyncHeadResult{{
						ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: tag, SizeBytes: &size,
					}}})
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/download-plan":
					var request api.ObjectDownloadPlanRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != key ||
						request.IfMatch != tag || request.VersionID != "" {
						t.Errorf("unexpected download plan request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_ = encoder.Encode(api.ObjectDownloadPlan{ETag: tag, SizeBytes: size, Manifest: manifest,
						PartProofs: []string{"proof-1", "proof-2"}, PartRangeRetries: true, ExpiresAt: time.Now().Add(time.Minute)})
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
					var request api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != key ||
						request.IfMatch != tag || !request.ValidSignedPartRead() || *request.PartNumber > 2 {
						t.Errorf("unexpected part signing request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					number := strconv.Itoa(int(*request.PartNumber))
					if r.Header.Get(api.ObjectDownloadPartProofHeader) != "proof-"+number {
						t.Error("part signing did not use the pinned proof")
					}
					offset := partOffsets[*request.PartNumber-1]
					headers := map[string]string{"If-Match": tag}
					if interval := request.PartResumeRange; interval != nil {
						if *request.PartNumber != 1 || interval.End != scenario.partSize-1 {
							t.Errorf("unexpected signed interval %+v", interval)
						}
						offset = interval.Start
						headers["Range"] = interval.RangeHeader()
					}
					_ = encoder.Encode(api.ObjectSignedRequest{
						URL:    "http://" + r.Host + "/part?number=" + number + "&offset=" + strconv.FormatInt(offset, 10),
						Method: http.MethodGet, Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
					})
				case r.Method == http.MethodGet && r.URL.Path == "/part":
					number, numberErr := strconv.Atoi(r.URL.Query().Get("number"))
					offset, offsetErr := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
					if numberErr != nil || offsetErr != nil || number < 1 || number > 2 || r.Header.Get("If-Match") != tag {
						t.Errorf("unexpected provider request %s", r.URL)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					part := manifest.Parts[number-1]
					start := partOffsets[number-1]
					interval := api.ObjectDownloadPartResumeRange{Start: offset, End: start + part.SizeBytes - 1}
					wantRange := ""
					if offset != start {
						wantRange = interval.RangeHeader()
					}
					if offset < start || offset > interval.End || r.Header.Get("Range") != wantRange {
						t.Errorf("unexpected Range header %q for %+v", r.Header.Get("Range"), interval)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					readsMu.Lock()
					reads = append(reads, offset)
					readsMu.Unlock()
					w.Header().Set("ETag", tag)
					w.Header().Set("Content-Length", strconv.FormatInt(interval.Size(), 10))
					w.Header().Set("Content-Range", interval.ContentRangeHeader(size))
					w.Header().Set("X-Amz-Mp-Parts-Count", "2")
					w.Header().Set("X-Amz-Checksum-Sha256", part.ChecksumSHA256)
					w.WriteHeader(http.StatusPartialContent)
					_, _ = io.CopyN(w, bucketSyncZeroReader{}, interval.Size())
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
			destination := t.TempDir()
			filename := filepath.Join(destination, key)
			planFile := filepath.Join(t.TempDir(), "restore.json")
			plan := bucketSyncPlan{App: "demo", Bucket: bucket, Directory: destination, Direction: "pull", Entries: []bucketSyncEntry{{
				Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: size},
			}}}
			if err := saveBucketSyncPlan(t.Context(), server.URL, planFile, &plan); err != nil {
				t.Fatal(err)
			}
			plan, digest, err := readSavedBucketSyncPlan(planFile)
			if err != nil {
				t.Fatal(err)
			}
			options := bucketSyncApplyOptions{parallel: 1, wrapPullStage: func(file *os.File) bucketSyncPullStage {
				return &bucketSyncLimitedStage{File: file, limit: scenario.interruptedAt, err: syscall.ENOSPC}
			}}
			report, err := applyBucketSync(t.Context(), api.NewClient(server.URL, "sync-pull-fixture-token"), plan, digest, options, nil)
			if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != "insufficient_space" || !report.Entries[0].Resumable {
				t.Fatalf("interrupted restore did not defer %+v (%v)", report, err)
			}
			if _, err := os.Lstat(filename); !os.IsNotExist(err) {
				t.Fatalf("interrupted restore published its destination (%v)", err)
			}
			dir, err := findBucketSyncCheckpoint(digest)
			if err != nil || dir == "" {
				t.Fatalf("could not find restore checkpoint (%v)", err)
			}
			checkpoint := bucketSyncEntryCheckpointPath(dir, 0)
			saved, err := loadBucketSyncEntryCheckpoint(checkpoint, plan.Entries[0])
			if err != nil || saved.PullParts == nil || !slices.Equal(saved.PullParts.Completed, []byte{0, 0}) ||
				len(saved.PullParts.Prefixes) != 1 || saved.PullParts.Prefixes[1] != (bucketDownloadPartPrefix{
				Size: scenario.savedOffset, SHA256: base64.StdEncoding.EncodeToString(zeroDigest(scenario.savedOffset)),
			}) {
				t.Fatalf("checkpoint does not record the durable prefix %+v (%v)", saved, err)
			}
			stage, err := os.OpenFile(filepath.Join(destination, saved.PullStage), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			info, err := stage.Stat()
			if err != nil || info.Size() != scenario.interruptedAt {
				_ = stage.Close()
				t.Fatalf("stage did not stop at the injected offset (%v, %v)", info, err)
			}
			resumeOffset := scenario.savedOffset
			if scenario.corrupt {
				_, err = stage.WriteAt([]byte{1}, 0)
				resumeOffset = 0
			}
			closeErr := stage.Close()
			if err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}

			const floor = 2 * mib
			probe := func(*os.Root) (uint64, uint64, error) {
				return 1, uint64(floor) + uint64(size-scenario.savedOffset), nil
			}
			client := api.NewClient(server.URL, "sync-pull-fixture-token")
			preflight, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
				checkpointDir: dir, minFreeBytes: floor, spaceProbe: bucketSyncTestVolumeProbe(probe),
			})
			if err != nil || preflight.Ready == scenario.corrupt || len(preflight.Filesystems) != 1 ||
				preflight.Filesystems[0].RequiredBytes != uint64(size-resumeOffset) {
				t.Fatalf("preflight did not account for the verified prefix: %+v (%v)", preflight, err)
			}
			report, err = applyBucketSync(t.Context(), client, plan, digest, bucketSyncApplyOptions{
				resume: true, parallel: 1, minFreeBytes: floor, spaceProbe: probe,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if scenario.corrupt {
				if len(report.Entries) != 1 || report.Entries[0].Status != "insufficient_space" || !report.Entries[0].Resumable {
					t.Fatalf("corrupt prefix must not reduce the reservation: %+v", report)
				}
				report = runBucketSyncPullReport(t, stdout, stderr,
					[]string{"bucket", "sync", "apply", planFile, "--confirm", "--resume", "--progress", "ndjson", "--json"}, 0)
			}
			if len(report.Entries) != 1 || report.Entries[0].Status != "completed" {
				t.Fatalf("resume did not complete %+v", report)
			}
			readsMu.Lock()
			got := slices.Clone(reads)
			readsMu.Unlock()
			if !slices.Equal(got, []int64{0, resumeOffset, scenario.partSize}) {
				t.Fatalf("unexpected provider read offsets %v", got)
			}
			root, err := os.OpenRoot(destination)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := verifyBucketSyncRestoredFile(t.Context(), root, bucketSyncLocalFile{
				Path: key, SizeBytes: size, SHA256: hex.EncodeToString(zeroDigest(size)),
			}); err != nil {
				t.Fatalf("restored file failed verification (%v)", err)
			}
		})
	}
}

type bucketSyncZeroReader struct{}

func (bucketSyncZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestBucketSyncPullMultipartResume(t *testing.T) {
	for _, scenario := range []struct {
		name                  string
		corrupt, changed      bool
		unavailable, asOf     bool
		signingUnavailable    bool
		reclaimSpace          bool
		interruptedRestart    bool
		resetSyncFailure      bool
		diskFull              bool
		guardSpace            bool
		wantStatus            string
		wantFirst, wantSecond int32
		wantWhole             int32
	}{
		{name: "reuse verified part", wantStatus: "completed", wantFirst: 1, wantSecond: 1},
		{name: "verified part reduces space needed", guardSpace: true, wantStatus: "completed", wantFirst: 1, wantSecond: 1},
		{name: "corrupt part needs space to retry", guardSpace: true, corrupt: true, wantStatus: "insufficient_space", wantFirst: 1},
		{name: "unavailable layout needs full reservation after reclaim", guardSpace: true, unavailable: true, wantStatus: "insufficient_space", wantFirst: 1},
		{name: "unavailable layout reclaims space for whole-object fallback", guardSpace: true, unavailable: true, reclaimSpace: true, wantStatus: "completed", wantFirst: 1, wantWhole: 1},
		{name: "versioned part signing disabled after planning", guardSpace: true, asOf: true, signingUnavailable: true, reclaimSpace: true, wantStatus: "completed", wantFirst: 1, wantWhole: 1},
		{name: "resume an interrupted whole-object restart", guardSpace: true, unavailable: true, reclaimSpace: true, interruptedRestart: true, wantStatus: "completed", wantFirst: 1, wantWhole: 1},
		{name: "failed stage reset sync keeps the multipart checkpoint", guardSpace: true, signingUnavailable: true, reclaimSpace: true, resetSyncFailure: true, wantStatus: "completed", wantFirst: 1, wantWhole: 1},
		{name: "disk fills during second part", diskFull: true, wantStatus: "completed", wantFirst: 1, wantSecond: 2},
		{name: "repair corrupt part", corrupt: true, wantStatus: "completed", wantFirst: 2, wantSecond: 1},
		{name: "remote revision changed", changed: true, wantStatus: "conflict", wantFirst: 1},
		{name: "layout no longer available", unavailable: true, wantStatus: "completed", wantFirst: 1, wantWhole: 1},
		{name: "resume a retained version", asOf: true, wantStatus: "completed", wantFirst: 1, wantSecond: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const tag, key = `"reviewed-2"`, "reports/archive.bin"
			cutoff := time.Date(2024, 11, 2, 18, 0, 0, 0, time.UTC)
			versionID, ifMatch := "", tag
			if scenario.asOf {
				versionID, ifMatch = uuid.NewString(), ""
			}
			first := bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes))
			second := []byte("last part")
			payloads := [][]byte{first, second}
			size := int64(len(first) + len(second))
			parts := make([]objectchecksum.Part, len(payloads))
			manifest := api.ObjectMultipartDownloadChecksum{}
			for i, data := range payloads {
				hash := sha256.Sum256(data)
				checksum := base64.StdEncoding.EncodeToString(hash[:])
				number := int32(i + 1)
				parts[i] = objectchecksum.Part{Number: number, Size: int64(len(data)), Value: checksum}
				manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{
					PartNumber: number, SizeBytes: int64(len(data)), ChecksumSHA256: checksum,
				})
			}
			composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
			if err != nil {
				t.Fatal(err)
			}
			manifest.ChecksumSHA256 = composite.Value
			bucket := uuid.NewString()
			bucketPath := "/v1/apps/demo/buckets/" + bucket
			var gets [2]atomic.Int32
			var wholeGets, secondSigns, heads atomic.Int32
			var resumed atomic.Bool
			waiting := make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				encoder := json.NewEncoder(w)
				switch {
				case !scenario.asOf && r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
					_ = encoder.Encode(api.BucketObjectPage{Items: []api.BucketObject{{Key: key, ETag: tag, SizeBytes: size}}})
				case scenario.asOf && r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/versions":
					_ = encoder.Encode(api.ObjectVersionList{Items: []api.ObjectVersion{
						{Key: key, ETag: tag, SizeBytes: size, VersionID: versionID, LastModified: cutoff},
					}})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets":
					writeBucketSyncVerifiedCatalog(w, bucket)
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/objects/sync-head":
					target := api.ObjectSyncHeadTarget{Key: key, VersionID: versionID}
					var request api.ObjectSyncHeadBatchRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !slices.Equal(request.Entries, []api.ObjectSyncHeadTarget{target}) {
						t.Errorf("unexpected preflight metadata request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					heads.Add(1)
					_ = encoder.Encode(api.ObjectSyncHeadBatch{Entries: []api.ObjectSyncHeadResult{{
						ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: tag, SizeBytes: &size,
					}}})
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/download-plan":
					var request api.ObjectDownloadPlanRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != key ||
						request.IfMatch != ifMatch || request.VersionID != versionID {
						t.Errorf("unexpected download plan request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if resumed.Load() && scenario.changed {
						api.WriteProblem(w, api.NewProblem(http.StatusPreconditionFailed, "object_storage_precondition_failed", "", ""))
						return
					}
					if resumed.Load() && scenario.unavailable {
						api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_download_plan_unavailable", "", ""))
						return
					}
					_ = encoder.Encode(api.ObjectDownloadPlan{
						ETag: tag, VersionID: versionID, SizeBytes: size, Manifest: manifest, PartProofs: []string{"proof-1", "proof-2"},
						ExpiresAt: time.Now().Add(time.Minute),
					})
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
					var request api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != key ||
						request.IfMatch != ifMatch || request.VersionID != versionID || request.Method != http.MethodGet {
						t.Errorf("unexpected download signing request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					number := "whole"
					if request.PartNumber != nil {
						number = strconv.Itoa(int(*request.PartNumber))
						if !request.ValidSignedPartRead() || r.Header.Get(api.ObjectDownloadPartProofHeader) != "proof-"+number {
							t.Errorf("part %s was not signed against its proof", number)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						if resumed.Load() && scenario.signingUnavailable {
							api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "", ""))
							return
						}
						if number == "2" && !scenario.diskFull && secondSigns.Add(1) == 1 {
							close(waiting)
							select {
							case <-ctx.Done():
							case <-r.Context().Done():
							}
							return
						}
					}
					headers := map[string]string{}
					if ifMatch != "" {
						headers["If-Match"], headers["X-Amz-Checksum-Mode"] = ifMatch, "ENABLED"
					}
					_ = encoder.Encode(api.ObjectSignedRequest{
						URL: "http://" + r.Host + "/read?part=" + number, Method: http.MethodGet,
						Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
					})
				case r.Method == http.MethodGet && r.URL.Path == "/read":
					if r.Header.Get("If-Match") != ifMatch || r.Header.Get("Authorization") != "" {
						t.Error("unguarded or authenticated provider request", r.Header)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					w.Header().Set("ETag", tag)
					if versionID != "" {
						w.Header().Set("X-Amz-Version-Id", versionID)
					}
					value := r.URL.Query().Get("part")
					if value == "whole" {
						wholeGets.Add(1)
						w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
						_, _ = w.Write(first)
						_, _ = w.Write(second)
						return
					}
					number, err := strconv.Atoi(value)
					if err != nil || number < 1 || number > len(payloads) {
						t.Error("invalid part request", value)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					index := number - 1
					gets[index].Add(1)
					part := payloads[index]
					start := int64(index) * int64(len(first))
					interval := api.ObjectDownloadPartResumeRange{Start: start, End: start + int64(len(part)) - 1}
					w.Header().Set("Content-Range", interval.ContentRangeHeader(size))
					w.Header().Set("Content-Length", strconv.Itoa(len(part)))
					w.Header().Set("X-Amz-Mp-Parts-Count", "2")
					w.Header().Set("X-Amz-Checksum-Sha256", manifest.Parts[index].ChecksumSHA256)
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(part)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer func() { cancel(); server.Close() }()

			stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
			destination := t.TempDir()
			filename := filepath.Join(destination, "archive.bin")
			planFile := filepath.Join(t.TempDir(), "plan.json")
			args := []string{"bucket", "sync", "plan", "demo", bucket, destination,
				"--direction", "pull", "--prefix", "reports/", "--out", planFile, "--json"}
			if scenario.asOf {
				args = append(args, "--as-of", cutoff.Format(time.RFC3339))
			}
			if code := run(args); code != 0 {
				t.Fatalf("plan exited %d, stdout %s, stderr %s", code, stdout, stderr)
			}
			plan, digest, err := readSavedBucketSyncPlan(planFile)
			if err != nil || len(plan.Entries) != 1 {
				t.Fatal("invalid pull plan", plan, err)
			}
			firstCtx, interrupt := context.WithCancel(ctx)
			firstDone := make(chan struct{})
			var firstReport bucketSyncApplyReport
			var firstErr error
			options := bucketSyncApplyOptions{parallel: 1, stagingLimit: size}
			firstStatus := "pending"
			if scenario.diskFull {
				options.wrapPullStage = func(file *os.File) bucketSyncPullStage {
					return &bucketSyncLimitedStage{File: file, limit: int64(len(first)) + 1, err: syscall.ENOSPC}
				}
				firstStatus = "insufficient_space"
			}
			go func() {
				defer close(firstDone)
				firstReport, firstErr = applyBucketSync(firstCtx, api.NewClient(server.URL, "sync-pull-fixture-token"),
					plan, digest, options, nil)
			}()
			defer func() { interrupt(); <-firstDone }()
			if !scenario.diskFull {
				select {
				case <-waiting:
				case <-ctx.Done():
					t.Fatal("apply did not reach the second part")
				}
				interrupt()
			}
			<-firstDone
			if _, err := os.Stat(filename); !os.IsNotExist(err) {
				t.Fatal("published a partial download", err)
			}
			if firstErr != nil || len(firstReport.Entries) != 1 || firstReport.Entries[0].Status != firstStatus || !firstReport.Entries[0].Resumable {
				t.Fatal("interruption did not retain the staged download", firstReport, firstErr)
			}
			checkpointDir, lock, err := openBucketSyncCheckpoint(digest, "", true)
			if err != nil {
				t.Fatal(err)
			}
			checkpointPath := bucketSyncEntryCheckpointPath(checkpointDir, 0)
			saved, err := loadBucketSyncEntryCheckpoint(checkpointPath, plan.Entries[0])
			_ = lock.Close()
			if err != nil || saved.PullParts == nil || !slices.Equal(saved.PullParts.Completed, []byte{1, 0}) {
				t.Fatalf("checkpoint lacks the verified first part: %+v (%v)", saved, err)
			}
			if scenario.diskFull {
				staged, err := os.ReadFile(filepath.Join(destination, saved.PullStage))
				if err != nil || len(staged) != len(first)+1 || !bytes.Equal(staged[:len(first)], first) || staged[len(first)] != second[0] {
					t.Fatalf("staging lost downloaded bytes: size %d (%v)", len(staged), err)
				}
				if gets[0].Load() != 1 || gets[1].Load() != 1 {
					t.Fatal("apply re-fetched a part before space was available")
				}
			}
			if scenario.corrupt {
				stage, err := os.OpenFile(filepath.Join(destination, saved.PullStage), os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = stage.WriteAt([]byte("corrupt"), 0)
				closeErr := stage.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
			}
			if scenario.interruptedRestart {
				// Earlier clients could clear the markers before freeing the stage.
				saved.PullParts = nil
				if err := writeBucketSyncCheckpoint(checkpointPath, saved); err != nil {
					t.Fatal(err)
				}
			}
			resumed.Store(true)
			var report bucketSyncApplyReport
			stagePath := filepath.Join(destination, saved.PullStage)
			if scenario.guardSpace {
				checkpointBefore, err := os.ReadFile(checkpointPath)
				if err != nil {
					t.Fatal(err)
				}
				stageBefore, err := os.ReadFile(stagePath)
				if err != nil {
					t.Fatal(err)
				}
				const floor = 2 << 20
				available := uint64(size) + floor/2
				if scenario.reclaimSpace || scenario.unavailable {
					available = floor + uint64(len(second))
					if !scenario.reclaimSpace {
						available--
					}
				}
				probe := func(*os.Root) (uint64, uint64, error) {
					info, err := os.Stat(stagePath)
					if os.IsNotExist(err) || err == nil && info.Size() == 0 {
						return 1, available + uint64(len(first)), nil
					}
					return 1, available, err
				}
				client := api.NewClient(server.URL, "sync-pull-fixture-token")
				preflight, err := preflightBucketSync(ctx, client, plan, bucketSyncPreflightOptions{
					checkpointDir: checkpointDir, minFreeBytes: floor, spaceProbe: bucketSyncTestVolumeProbe(probe),
				})
				ready := scenario.wantStatus == "completed"
				reclaimsStage := scenario.unavailable || scenario.interruptedRestart
				wantPreflight, wantRequired, wantHeads := "ready", uint64(len(second)), int32(1)
				if !ready {
					wantPreflight, wantRequired, wantHeads = "insufficient_space", uint64(size), 0
				}
				if reclaimsStage {
					// The whole object must be fetched again. Its old stage
					// contributes reclaimable space to the estimate.
					wantRequired = uint64(size)
				}
				if err != nil || preflight.Ready != ready || len(preflight.Entries) != 1 ||
					preflight.Entries[0].Status != wantPreflight || len(preflight.Filesystems) != 1 {
					t.Fatalf("unexpected preflight report %+v (%v)", preflight, err)
				}
				filesystem := preflight.Filesystems[0]
				if filesystem.RequiredBytes != wantRequired || filesystem.AvailableBytes == nil ||
					*filesystem.AvailableBytes != available || filesystem.MinFreeBytes != floor ||
					(filesystem.ReclaimableBytes > 0) != reclaimsStage {
					t.Fatalf("unexpected preflight capacity %+v", filesystem)
				}
				if heads.Load() != wantHeads || gets[0].Load() != 1 || gets[1].Load() != 0 || wholeGets.Load() != 0 {
					t.Fatal("preflight made unexpected metadata or data requests")
				}
				if _, err := os.Lstat(filename); !os.IsNotExist(err) {
					t.Fatalf("preflight published the destination (%v)", err)
				}
				checkUnchanged := func(phase string) {
					t.Helper()
					checkpointAfter, err := os.ReadFile(checkpointPath)
					if err != nil || !bytes.Equal(checkpointAfter, checkpointBefore) {
						t.Fatalf("%s changed the checkpoint (%v)", phase, err)
					}
					stageAfter, err := os.ReadFile(stagePath)
					if err != nil || !bytes.Equal(stageAfter, stageBefore) {
						t.Fatalf("%s changed the staged data (%v)", phase, err)
					}
				}
				checkUnchanged("preflight")

				resumeOptions := bucketSyncApplyOptions{
					resume: true, parallel: 1, minFreeBytes: floor, spaceProbe: probe,
				}
				if scenario.resetSyncFailure {
					resumeOptions.wrapPullStage = func(file *os.File) bucketSyncPullStage {
						return &bucketSyncResetSyncFailureStage{File: file}
					}
					failed, err := applyBucketSync(ctx, client, plan, digest, resumeOptions, nil)
					if err != nil || len(failed.Entries) != 1 || failed.Entries[0].Status != "failed" || !failed.Entries[0].Resumable {
						t.Fatalf("stage reset failure did not leave a resumable restore: %+v (%v)", failed, err)
					}
					if body, err := os.ReadFile(checkpointPath); err != nil || !bytes.Equal(body, checkpointBefore) {
						t.Fatalf("failed stage reset sync changed the multipart checkpoint: %v", err)
					}
					resumeOptions.wrapPullStage = nil
				}
				report, err = applyBucketSync(ctx, client, plan, digest, resumeOptions, nil)
				if err != nil {
					t.Fatal(err)
				}
				if scenario.wantStatus == "insufficient_space" {
					if scenario.unavailable {
						if _, err := os.Lstat(stagePath); !os.IsNotExist(err) {
							t.Fatalf("obsolete stage was not reclaimed: %v", err)
						}
						if body, err := os.ReadFile(checkpointPath); err != nil || !bytes.Equal(body, checkpointBefore) {
							t.Fatalf("reclaim deferral changed the resumable checkpoint: %v", err)
						}
					} else {
						checkUnchanged("apply deferral")
					}
				}
			} else {
				wantCode := 0
				if scenario.changed {
					wantCode = 1
				}
				report = runBucketSyncPullReport(t, stdout, stderr,
					[]string{"bucket", "sync", "apply", planFile, "--confirm", "--resume", "--progress", "ndjson", "--json"}, wantCode)
			}
			if len(report.Entries) != 1 || report.Entries[0].Status != scenario.wantStatus || report.Entries[0].Version != versionID {
				t.Fatalf("unexpected resume report %+v", report)
			}
			if scenario.wantStatus != "completed" {
				if _, err := os.Stat(filename); !os.IsNotExist(err) {
					t.Fatalf("published an incomplete restore (%v)", err)
				}
			} else {
				data, err := os.ReadFile(filename)
				if err != nil || int64(len(data)) != size ||
					!bytes.Equal(data[:len(first)], first) || !bytes.Equal(data[len(first):], second) {
					t.Fatalf("downloaded file did not match (%v)", err)
				}
			}
			if a, b, whole := gets[0].Load(), gets[1].Load(), wholeGets.Load(); a != scenario.wantFirst ||
				b != scenario.wantSecond || whole != scenario.wantWhole {
				t.Fatalf("unexpected data requests: first=%d second=%d whole=%d", a, b, whole)
			}
			if scenario.wantStatus == "insufficient_space" {
				if !report.Entries[0].Resumable {
					t.Fatal("space deferral should be resumable")
				}
			} else if _, err := os.Lstat(stagePath); !os.IsNotExist(err) {
				t.Fatal("terminal pull left its staging file behind", err)
			}
		})
	}
}

type bucketSyncResetSyncFailureStage struct {
	*os.File
}

func (stage *bucketSyncResetSyncFailureStage) Sync() error {
	info, err := stage.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return syscall.EIO
	}
	return stage.File.Sync()
}
