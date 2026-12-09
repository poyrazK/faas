package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type bucketDownloadVerificationGate struct {
	started chan struct{}
	resume  chan struct{}
}

type bucketDownloadGatedReader struct {
	ctx context.Context
	io.ReaderAt
	gates map[int64]bucketDownloadVerificationGate
}

func (r bucketDownloadGatedReader) ReadAt(p []byte, offset int64) (int, error) {
	if gate, ok := r.gates[offset]; ok {
		close(gate.started)
		select {
		case <-gate.resume:
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
	return r.ReaderAt.ReadAt(p, offset)
}

func TestBucketDownloadResumeOverlapsVerification(t *testing.T) {
	for _, tc := range []struct {
		name          string
		planned       bool
		batchFallback bool
		batchRequests int32
	}{
		{name: "individual signing"},
		{name: "batch signing", planned: true, batchRequests: 2},
		{name: "older batch signer", planned: true, batchFallback: true, batchRequests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const etag, object = "\"selected\"", "abcDEFGHIjkl"
			const partSize = 3
			parts := make([]api.ObjectMultipartDownloadPart, 0, len(object)/partSize)
			var proofs []string
			for start := 0; start < len(object); start += partSize {
				sum := sha256.Sum256([]byte(object[start : start+partSize]))
				number := len(parts) + 1
				parts = append(parts, api.ObjectMultipartDownloadPart{
					PartNumber: int32(number), SizeBytes: partSize, ChecksumSHA256: base64.StdEncoding.EncodeToString(sum[:]),
				})
				proofs = append(proofs, fmt.Sprint("proof-", number))
			}
			plan := bucketDownloadPlan{ETag: etag, Size: int64(len(object)), Manifest: &api.ObjectMultipartDownloadChecksum{Parts: parts}}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			allowMissing := make(chan struct{})
			requests := make(chan int, len(parts))
			var batchRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sign := func(number int32) api.ObjectSignedRequest {
					return api.ObjectSignedRequest{Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
						URL:     fmt.Sprintf("http://%s/object?part=%d", r.Host, number),
						Headers: map[string]string{"If-Match": etag, "X-Amz-Checksum-Mode": "ENABLED"}}
				}
				switch {
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download-plan/parts"):
					batchRequests.Add(1)
					if tc.batchFallback {
						http.NotFound(w, r)
						return
					}
					var req api.ObjectDownloadPartBatchRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.IfMatch != etag || len(req.Parts) == 0 {
						t.Error("invalid part signing batch", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var signed api.ObjectDownloadPartBatch
					for _, part := range req.Parts {
						if part.PartNumber < 1 || int(part.PartNumber) > len(parts) ||
							part.PartNumber == 2 || part.Proof != proofs[part.PartNumber-1] {
							t.Error("batch attempted to sign an unexpected part", part)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						signed.Parts = append(signed.Parts, api.ObjectDownloadSignedPart{PartNumber: part.PartNumber, Signed: sign(part.PartNumber)})
					}
					_ = json.NewEncoder(w).Encode(signed)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/signed-url"):
					var req api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.ValidSignedPartRead() || req.IfMatch != etag ||
						int(*req.PartNumber) > len(parts) || *req.PartNumber == 2 ||
						tc.planned && r.Header.Get(api.ObjectDownloadPartProofHeader) != proofs[*req.PartNumber-1] {
						t.Error("invalid part signing request", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_ = json.NewEncoder(w).Encode(sign(*req.PartNumber))
				case r.Method == http.MethodGet && r.URL.Path == "/object":
					number, err := strconv.Atoi(r.URL.Query().Get("part"))
					if err != nil || number < 1 || number > len(parts) || r.Header.Get("If-Match") != etag {
						t.Error("download did not select the pinned part", r.URL.Query(), err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					requests <- number
					if number > 2 {
						select {
						case <-allowMissing:
						case <-r.Context().Done():
							return
						}
					}
					offset := (number - 1) * partSize
					w.Header().Set("ETag", etag)
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+partSize-1, len(object)))
					w.Header().Set("Content-Length", strconv.Itoa(partSize))
					w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(len(parts)))
					w.Header().Set("X-Amz-Checksum-Sha256", parts[number-1].ChecksumSHA256)
					w.WriteHeader(http.StatusPartialContent)
					_, _ = io.WriteString(w, object[offset:offset+partSize])
				default:
					http.NotFound(w, r)
				}
			}))
			defer func() { cancel(); server.Close() }()

			file, err := os.Create(filepath.Join(t.TempDir(), "stage"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = file.Close() }()
			if _, err := file.WriteString("!bcDEF"); err != nil {
				t.Fatal(err)
			}
			first := bucketDownloadVerificationGate{started: make(chan struct{}), resume: make(chan struct{})}
			second := bucketDownloadVerificationGate{started: make(chan struct{}), resume: make(chan struct{})}
			reader := bucketDownloadGatedReader{ctx: ctx, ReaderAt: file, gates: map[int64]bucketDownloadVerificationGate{0: first, partSize: second}}
			client := api.NewClient(server.URL, "fixture-token")
			if tc.planned {
				plan.proofs = &bucketDownloadProofCache{client: client, expires: time.Now().Add(time.Minute), proofs: proofs}
			}
			completed := make(chan int, len(parts))
			done := make(chan error, 1)
			go func() {
				options := bucketTransferOptions{app: "demo", bucket: "test", key: "key", parallel: 3}
				done <- transferResumedBucketParts(ctx, client, options, file, reader, plan, []byte{1, 1, 0, 0},
					func(number int32) error {
						completed <- int(number)
						return nil
					})
			}()
			waitForVerification := func(gate bucketDownloadVerificationGate) {
				t.Helper()
				select {
				case <-gate.started:
				case err := <-done:
					t.Fatal("transfer returned before verification", err)
				case <-ctx.Done():
					t.Fatal("verification did not start", ctx.Err())
				}
			}
			expectParts := func(events <-chan int, numbers ...int) {
				t.Helper()
				expected := make(map[int]bool, len(numbers))
				for _, number := range numbers {
					expected[number] = true
				}
				for len(expected) > 0 {
					select {
					case number := <-events:
						if !expected[number] {
							t.Fatal("unexpected transfer part", number, expected)
						}
						delete(expected, number)
					case err := <-done:
						t.Fatal("transfer returned before expected parts", err, expected)
					case <-ctx.Done():
						t.Fatal("expected parts did not transfer", expected, ctx.Err())
					}
				}
			}
			waitForVerification(first)
			expectParts(requests, 3, 4)
			close(first.resume)
			waitForVerification(second)
			expectParts(requests, 1)
			expectParts(completed, 1)
			close(allowMissing)
			expectParts(completed, 3, 4)
			select {
			case err := <-done:
				t.Fatal("transfer returned while a saved part still needed verification", err)
			case <-time.After(40 * time.Millisecond):
			}
			close(second.resume)
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case number := <-requests:
				t.Fatal("downloaded an extra part", number)
			default:
			}
			if got := batchRequests.Load(); got != tc.batchRequests {
				t.Fatal("unexpected number of signing batches", got, tc.batchRequests)
			}
			out := make([]byte, len(object))
			if _, err := file.ReadAt(out, 0); err != nil || string(out) != object {
				t.Fatal("staged object differs after repair", string(out), err)
			}
		})
	}
}
