package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type bucketDownloadTestMarkers struct {
	writeAt func([]byte, int64) (int, error)
	sync    func() error
}

func (m bucketDownloadTestMarkers) WriteAt(b []byte, offset int64) (int, error) {
	return m.writeAt(b, offset)
}

func (m bucketDownloadTestMarkers) Sync() error {
	return m.sync()
}

func TestBucketDownloadCompletionCheckpointBatch(t *testing.T) {
	const workers = 16
	markerFailure := errors.New("marker sync failed")
	for _, tc := range []struct {
		name      string
		mixed     bool
		markerErr error
	}{
		{name: "16 completed parts share one data and marker sync"},
		{name: "completed parts share the batch with partial checkpoints", mixed: true},
		{name: "failed marker sync preserves saved prefixes", mixed: true, markerErr: markerFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				previous := bucketDownloadPartPrefix{Size: bucketDownloadCheckpointInterval, SHA256: "previous"}
				saved := bucketDownloadPartPrefix{Size: bucketDownloadCheckpointInterval, SHA256: "saved"}
				var markers [workers]byte
				var dataSyncs, markerSyncs, partialWrites int
				markerSyncing, finishSync := make(chan struct{}), make(chan struct{})
				progress := bucketDownloadTestMarkers{
					writeAt: func(b []byte, offset int64) (int, error) {
						if dataSyncs != 1 {
							t.Error("completion marker written before staged data was synced")
						}
						return copy(markers[offset:], b), nil
					},
					sync: func() error {
						markerSyncs++
						if markerSyncs == 1 {
							close(markerSyncing)
						}
						<-finishSync
						return tc.markerErr
					},
				}
				checkpoint := &bucketDownloadCheckpointWriter{
					syncData: func() error { dataSyncs++; return nil },
					writeCompleted: func(numbers []int32) error {
						return writeBucketDownloadCompletedParts(progress, numbers)
					},
					writeParts: func(parts map[int32]bucketDownloadPartPrefix) error {
						partialWrites++
						if markerSyncs != 1 || tc.markerErr != nil {
							t.Error("saved prefixes changed before completion markers were durable")
						}
						if _, ok := parts[1]; ok {
							t.Error("partial checkpoint for a completed part was retained")
						}
						return nil
					},
					batchSize: workers, batchWindow: bucketDownloadCheckpointBatchWindow,
					parts: make(map[int32]bucketDownloadPartPrefix),
				}
				if tc.mixed {
					checkpoint.parts[1] = previous
				}
				started := time.Now()
				results := make(chan error, workers)
				for number := int32(1); number <= workers; number++ {
					go func() {
						if tc.mixed && number%2 == 0 {
							results <- checkpoint.save(number, saved)
						} else {
							results <- checkpoint.complete(number)
						}
					}()
				}
				<-markerSyncing
				synctest.Wait()
				select {
				case err := <-results:
					close(finishSync)
					t.Fatal("worker returned before markers were synced", err)
				default:
				}
				close(finishSync)
				for range workers {
					if err := <-results; !errors.Is(err, tc.markerErr) {
						t.Fatal("unexpected worker result", err, tc.markerErr)
					}
				}
				wantPartialWrites := 0
				if tc.mixed && tc.markerErr == nil {
					wantPartialWrites = 1
				}
				if dataSyncs != 1 || markerSyncs != 1 || partialWrites != wantPartialWrites || time.Since(started) != 0 {
					t.Fatal("unexpected checkpoint operations or wait", dataSyncs, markerSyncs, partialWrites, time.Since(started))
				}
				for i, marker := range markers {
					var wantMarker byte = 1
					wantPrefix := bucketDownloadPartPrefix{}
					if tc.mixed && (i+1)%2 == 0 {
						wantMarker = 0
						if tc.markerErr == nil {
							wantPrefix = saved
						}
					}
					if i == 0 && tc.markerErr != nil {
						wantPrefix = previous
					}
					if marker != wantMarker || checkpoint.parts[int32(i+1)] != wantPrefix {
						t.Fatal("unexpected progress for part", i+1, marker, checkpoint.parts[int32(i+1)])
					}
				}
			})
		})
	}
}

func TestBucketDownloadCompletionCheckpointRecoversInterruptedCommit(t *testing.T) {
	const etag = "\"original\""
	offsets := [...]int{0, 3, 7, len(resumeTestObject)}
	manifest := api.ObjectMultipartDownloadChecksum{}
	for i, end := range offsets[1:] {
		start := offsets[i]
		digest := sha256.Sum256([]byte(resumeTestObject[start:end]))
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{
			PartNumber: int32(i + 1), SizeBytes: int64(end - start), ChecksumSHA256: base64.StdEncoding.EncodeToString(digest[:]),
		})
	}
	plan := bucketDownloadPlan{ETag: etag, Size: int64(len(resumeTestObject)), Manifest: &manifest}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	data, err := openBucketDownloadStateFile(root, downloadCheckpointData, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	if _, err := data.WriteString(resumeTestObject); err != nil {
		t.Fatal(err)
	}
	markers, err := openBucketDownloadStateFile(root, downloadCheckpointProgress, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = markers.Close() }()
	checkpoint := newBucketDownloadCheckpointWriter(data, 1)
	checkpoint.writeCompleted = func(numbers []int32) error {
		return writeBucketDownloadCompletedParts(markers, numbers)
	}
	if err := checkpoint.complete(1); err != nil {
		t.Fatal(err)
	}

	interrupted := errors.New("interrupted marker write")
	var marked int
	progress := bucketDownloadTestMarkers{
		writeAt: func(b []byte, offset int64) (int, error) {
			if marked != 0 {
				return 0, interrupted
			}
			marked = int(offset) + 1
			return markers.WriteAt(b, offset)
		},
		sync: func() error {
			t.Error("marker sync followed an interrupted write")
			return nil
		},
	}
	checkpoint.batchSize, checkpoint.batchWindow = 2, time.Minute
	checkpoint.writeCompleted = func(numbers []int32) error {
		return writeBucketDownloadCompletedParts(progress, numbers)
	}
	results := make(chan error, 2)
	for number := int32(2); number <= 3; number++ {
		go func() { results <- checkpoint.complete(number) }()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 2 {
		select {
		case err := <-results:
			if !errors.Is(err, interrupted) {
				t.Fatal("worker missed the interrupted commit", err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if marked < 2 || marked > 3 {
		t.Fatal("invalid part in interrupted batch", marked)
	}
	// The marked part must be read again after damage. The other part was
	// staged successfully, but its completion marker was never written.
	if _, err := data.WriteAt([]byte("!"), int64(offsets[marked-1])); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	if err := markers.Close(); err != nil {
		t.Fatal(err)
	}

	var reads [len(offsets) - 1]atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.ValidSignedPartRead() ||
				request.IfMatch != etag || *request.PartNumber > int32(len(manifest.Parts)) {
				t.Error("unexpected signing request", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: http.MethodGet, URL: fmt.Sprintf("http://%s/object?part=%d", r.Host, *request.PartNumber),
				Headers: map[string]string{"If-Match": etag}, ExpiresAt: time.Now().Add(time.Minute),
			})
			return
		}
		number, err := strconv.Atoi(r.URL.Query().Get("part"))
		if r.Method != http.MethodGet || r.URL.Path != "/object" ||
			err != nil || number < 1 || number > len(manifest.Parts) || r.Header.Get("If-Match") != etag {
			t.Error("unexpected download request", r.Method, r.URL, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reads[number-1].Add(1)
		start, end := offsets[number-1], offsets[number]
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(resumeTestObject)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start))
		w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(len(manifest.Parts)))
		w.Header().Set("X-Amz-Checksum-Sha256", manifest.Parts[number-1].ChecksumSHA256)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, resumeTestObject[start:end])
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "output")
	options := bucketTransferOptions{app: "demo", bucket: "test", key: "key", parallel: 2}
	if err := resumeBucketDownloadData(ctx, api.NewClient(server.URL, "fixture-token"), options, root, destination, nil, plan); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != resumeTestObject {
		t.Fatal("resume did not publish the verified file", string(got), err)
	}
	for i, want := range []int32{0, 1, 1} {
		if got := reads[i].Load(); got != want {
			t.Fatal("unexpected restart reads for part", i+1, got, want)
		}
	}
}
