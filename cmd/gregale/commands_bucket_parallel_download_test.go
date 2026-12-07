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

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketParallelDownload(t *testing.T) {
	for _, tc := range []struct {
		name  string
		error string
	}{
		{name: "interrupted part retries with its original URL"},
		{name: "replaced object", error: "object changed"},
		{name: "corrupt bytes", error: "SHA-256 does not match"},
		{name: "wrong range", error: "response differs from the verified layout"},
		{name: "invalid manifest", error: "verified SHA-256 multipart layout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const etag, fullBody = `"original"`, "abcDEFGhi"
			manifest := api.ObjectMultipartDownloadChecksum{}
			var parts []objectchecksum.Part
			for i, content := range []string{"abc", "DEFG", "hi"} {
				sum := sha256.Sum256([]byte(content))
				hash := base64.StdEncoding.EncodeToString(sum[:])
				manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{
					PartNumber: int32(i + 1), SizeBytes: int64(len(content)), ChecksumSHA256: hash,
				})
				parts = append(parts, objectchecksum.Part{Number: int32(i + 1), Size: int64(len(content)), Value: hash})
			}
			built, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
			if err != nil {
				t.Fatal(err)
			}
			manifest.ChecksumSHA256 = built.Value
			if tc.name == "invalid manifest" {
				manifest.ChecksumSHA256 = "wrong"
			}
			var arrived atomic.Int32
			overlap := make(chan struct{})
			var reads, signs [3]atomic.Int32
			data := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("unexpected headers on the unauthenticated data request")
				}
				w.Header().Set("ETag", etag)
				if r.Method == http.MethodHead && r.URL.Path == "/object" {
					w.Header().Set("Content-Length", strconv.Itoa(len(fullBody)))
					return
				}
				n, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
				if r.Method != http.MethodGet || r.URL.Path != "/object" || err != nil || n < 1 || n > len(parts) ||
					r.Header.Get("If-Match") != etag || r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
					t.Error("download requested data without a pinned part")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				attempt := reads[n-1].Add(1)
				if tc.error == "" && n <= 2 && attempt == 1 {
					if arrived.Add(1) == 2 {
						close(overlap)
					}
					select {
					case <-overlap:
					case <-r.Context().Done():
						return
					}
				}
				if tc.name == "replaced object" && n == 2 {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
				offset := []int{0, 3, 7}[n-1]
				part := parts[n-1]
				content := fullBody[offset : offset+int(part.Size)]
				if tc.name == "corrupt bytes" && n == 2 {
					content = "bad!"
				}
				first := offset
				if tc.name == "wrong range" && n == 2 {
					first = 0
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, first+len(content)-1, len(fullBody)))
				w.Header().Set("Content-Length", strconv.Itoa(len(content)))
				w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(len(parts)))
				w.Header().Set("X-Amz-Checksum-Sha256", part.Value)
				w.WriteHeader(http.StatusPartialContent)
				if tc.error == "" && n == 2 && attempt == 1 {
					content = content[:1]
				}
				_, _ = io.WriteString(w, content)
			}))
			defer data.Close()
			bucket := uuid.NewString()
			control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/download-plan") {
					http.NotFound(w, r)
					return
				}
				var request api.ObjectSignRequest
				if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/buckets/"+bucket+"/signed-url" ||
					json.NewDecoder(r.Body).Decode(&request) != nil || request.Key != "key" || request.ExpiresIn != bucketDownloadURLTTL {
					t.Error("unexpected signing request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				signed := api.ObjectSignedRequest{Method: request.Method, URL: data.URL + "/object", ExpiresAt: time.Now().Add(time.Minute)}
				switch {
				case request.Method == http.MethodHead && request.PartNumber == nil && !request.VerifyMultipart:
				case request.Method == http.MethodGet && request.VerifyMultipart && request.PartNumber == nil && request.IfMatch == etag && request.ChecksumMode == "ENABLED":
					signed.MultipartChecksum = &manifest
				case request.ValidSignedPartRead() && request.IfMatch == etag && request.ChecksumMode == "ENABLED" &&
					*request.PartNumber <= int32(len(parts)):
					n := *request.PartNumber
					signs[n-1].Add(1)
					signed.URL += "?partNumber=" + strconv.Itoa(int(n))
					signed.Headers = map[string]string{"If-Match": request.IfMatch, "X-Amz-Checksum-Mode": request.ChecksumMode}
				default:
					t.Error("unscoped signing request", request)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(signed)
			}))
			defer control.Close()
			file := filepath.Join(t.TempDir(), "destination")
			if err := os.WriteFile(file, []byte("previous"), 0600); err != nil {
				t.Fatal(err)
			}
			o, err := parseBucketTransfer([]string{"download", "demo", bucket, "key", file, "--parallel", "2", "--force"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			result, err := runBucketTransfer(ctx, api.NewClient(control.URL, "fixture-token"), o)
			content, readErr := os.ReadFile(file)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.error == "" {
				if err != nil || result.Status != "completed" || result.ETag != etag || result.Bytes != int64(len(fullBody)) || string(content) != fullBody {
					t.Fatal("part download did not publish the verified object", result, string(content), err)
				}
				for i, wantReads := range []int32{1, 2, 1} {
					if reads[i].Load() != wantReads || signs[i].Load() != 1 {
						t.Fatalf("part %d used %d reads and %d signing calls, want %d reads and one signing call",
							i+1, reads[i].Load(), signs[i].Load(), wantReads)
					}
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.error) || result.Status != "" || string(content) != "previous" {
					t.Fatal("failed download altered the destination", result, string(content), err)
				}
				if tc.name == "invalid manifest" && (signs[0].Load() != 0 || signs[1].Load() != 0 || signs[2].Load() != 0) {
					t.Fatal("issued a part capability before validating the manifest")
				}
				if tc.name != "invalid manifest" && reads[1].Load() != 1 {
					t.Fatal("retried invalid part data", reads[1].Load())
				}
			}
			entries, err := os.ReadDir(filepath.Dir(file))
			if err != nil || len(entries) != 1 {
				t.Fatal("staged files were left behind", entries, err)
			}
		})
	}
}

func TestBucketParallelDownloadFlags(t *testing.T) {
	bucket := uuid.NewString()
	base := []string{"download", "app", bucket, "key", "file"}
	for _, invalid := range [][]string{{"--parallel", "0"}, {"--parallel", "-1"}, {"--parallel", "17"}, {"--parallel", "2", "--version-id", "null"}} {
		if _, err := parseBucketTransfer(append(append([]string(nil), base...), invalid...)); err == nil {
			t.Fatal("accepted invalid parallel download options", invalid)
		}
	}
	if o, err := parseBucketTransfer(append(base, "--parallel", "16")); err != nil || o.parallel != bucketDownloadMaxWorkers {
		t.Fatal("failed to parse maximum worker count", o.parallel, err)
	}
	versionID := uuid.NewString()
	if o, err := parseBucketTransfer(append(base, "--parallel", "2", "--version-id", versionID)); err != nil || o.versionID != versionID || o.parallel != 2 {
		t.Fatal("failed to combine an immutable version with parallel download", o, err)
	}
}
