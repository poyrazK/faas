package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketParallelDownloadPartRangeRetry(t *testing.T) {
	const (
		etag       = `"selected"`
		prefixSize = 6 << 20
		partSize   = 8 << 20
	)
	body := append(bytes.Repeat([]byte("a"), prefixSize), bytes.Repeat([]byte("b"), partSize-prefixSize)...)
	sum := sha256.Sum256(body)
	checksum := base64.StdEncoding.EncodeToString(sum[:])
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite},
		[]objectchecksum.Part{{Number: 1, Size: partSize, Value: checksum}})
	if err != nil {
		t.Fatal(err)
	}
	manifest := api.ObjectMultipartDownloadChecksum{
		ChecksumSHA256: composite.Value,
		Parts:          []api.ObjectMultipartDownloadPart{{PartNumber: 1, SizeBytes: partSize, ChecksumSHA256: checksum}},
	}
	for _, tc := range []struct {
		name, wantError                       string
		versioned, oldPlan, unsupported       bool
		badRange, changed, corrupt, dropAgain bool
		temporarySuffix                       bool
	}{
		{name: "suffix"},
		{name: "versioned suffix", versioned: true},
		{name: "suffix interrupted again", dropAgain: true},
		{name: "suffix retries its original URL", temporarySuffix: true},
		{name: "old plan retries full part", oldPlan: true},
		{name: "unsupported range retries full part", unsupported: true},
		{name: "wrong range", badRange: true, wantError: "response differs"},
		{name: "changed ETag", changed: true, wantError: "object changed"},
		{name: "changed version", versioned: true, changed: true, wantError: "response differs"},
		{name: "corrupt prefix", corrupt: true, wantError: "SHA-256 does not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var version string
			if tc.versioned {
				version = uuid.NewString()
			}
			var full, retries, suffixSigns atomic.Int32
			var sent atomic.Int64
			data := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("versionId"); got != version || r.Header.Get("Accept-Encoding") != "identity" ||
					(version == "" && r.Header.Get("If-Match") != etag) {
					t.Error("data request lacks the revision or transport headers")
				}
				w.Header().Set("ETag", etag)
				if version != "" {
					w.Header().Set("X-Amz-Version-Id", version)
				}
				first, output := 0, body
				if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
					first = prefixSize
					attempt := retries.Add(1)
					if tc.dropAgain && attempt == 2 {
						first += 1 << 20
					}
					if rangeHeader != fmt.Sprintf("bytes=%d-%d", first, partSize-1) || r.URL.Query().Has("partNumber") {
						t.Error("unexpected suffix request", rangeHeader, r.URL.Query())
					}
					if tc.temporarySuffix && attempt == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					if tc.unsupported {
						w.WriteHeader(http.StatusNotImplemented)
						return
					}
					if tc.changed && version == "" {
						w.WriteHeader(http.StatusPreconditionFailed)
						return
					}
					if tc.changed {
						w.Header().Set("X-Amz-Version-Id", uuid.NewString())
					}
					output = body[first:]
				} else {
					if r.URL.Query().Get("partNumber") != "1" {
						t.Error("full-part read lacks its part number")
					}
					w.Header().Set("X-Amz-Mp-Parts-Count", "1")
					w.Header().Set("X-Amz-Checksum-Sha256", checksum)
					if full.Add(1) == 1 {
						output = body[:prefixSize]
						if tc.corrupt {
							output = bytes.Clone(output)
							output[0] ^= 1
						}
					}
				}
				if tc.dropAgain && first == prefixSize {
					output = output[:1<<20]
				}
				w.Header().Set("Content-Length", strconv.Itoa(partSize-first))
				if tc.badRange && first > 0 {
					first--
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, partSize-1, partSize))
				sent.Add(int64(len(output)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(output)
			}))
			defer data.Close()
			control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/download-plan") {
					_ = json.NewEncoder(w).Encode(api.ObjectDownloadPlan{
						ETag: etag, VersionID: version, SizeBytes: partSize, Manifest: manifest, PartProofs: []string{"proof"},
						ExpiresAt: time.Now().Add(time.Minute), PartRangeRetries: !tc.oldPlan,
					})
					return
				}
				var req api.ObjectSignRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil || !req.ValidSignedPartRead() ||
					req.VersionID != version || *req.PartNumber != 1 || r.Header.Get(api.ObjectDownloadPartProofHeader) != "proof" {
					t.Error("invalid part signing request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				signed := api.ObjectSignedRequest{Method: http.MethodGet, URL: data.URL + "/object?", ExpiresAt: time.Now().Add(time.Minute),
					Headers: map[string]string{"If-Match": req.IfMatch}}
				if version != "" {
					signed.URL += "versionId=" + version + "&"
				}
				if req.PartResumeRange == nil {
					signed.URL += "partNumber=1"
				} else {
					suffixSigns.Add(1)
					signed.Headers["Range"] = req.PartResumeRange.RangeHeader()
				}
				_ = json.NewEncoder(w).Encode(signed)
			}))
			defer control.Close()

			destination := filepath.Join(t.TempDir(), "output")
			o := bucketTransferOptions{action: "download", app: "demo", bucket: uuid.NewString(),
				key: "key", path: destination, parallel: 1, versionID: version}
			_, err := downloadBucketFile(t.Context(), api.NewClient(control.URL, "fixture-token"), o)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatal("download error:", err)
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatal("failed download published a file", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(destination)
			if err != nil || !bytes.Equal(content, body) {
				t.Fatal("download did not publish the verified part", err)
			}
			wantFull, wantRetries, wantSent := int32(1), int32(1), int64(partSize)
			if tc.dropAgain || tc.temporarySuffix {
				wantRetries = 2
			}
			if tc.oldPlan || tc.unsupported {
				wantFull, wantSent = 2, prefixSize+partSize
			}
			if tc.oldPlan {
				wantRetries = 0
			}
			if full.Load() != wantFull || retries.Load() != wantRetries || sent.Load() != wantSent {
				t.Fatalf("full reads %d, range reads %d, bytes sent %d", full.Load(), retries.Load(), sent.Load())
			}
			if tc.temporarySuffix && suffixSigns.Load() != 1 {
				t.Fatalf("retry signed the same suffix %d times", suffixSigns.Load())
			}
		})
	}
}
