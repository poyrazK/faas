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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketDownloadRetriesOriginalPartGrant(t *testing.T) {
	const body, etag, prefix = "ab", `"selected"`, "/v1/apps/demo/buckets/bucket"
	manifest := &api.ObjectMultipartDownloadChecksum{}
	for i := range len(body) {
		sum := sha256.Sum256([]byte(body[i : i+1]))
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{
			PartNumber: int32(i + 1), SizeBytes: 1, ChecksumSHA256: base64.StdEncoding.EncodeToString(sum[:]),
		})
	}
	for _, tc := range []struct {
		name             string
		individual       bool
		claimed          bool
		expires          bool
		expiredResponse  bool
		failure          int
		wantSigningCalls int32
	}{
		{name: "batch grant holds the last slot", failure: http.StatusServiceUnavailable},
		{name: "batch grant was already claimed", claimed: true, failure: http.StatusServiceUnavailable, wantSigningCalls: 1},
		{name: "batch read receives a bad gateway response", failure: http.StatusBadGateway},
		{name: "batch grant expires on its first request", expires: true, failure: http.StatusForbidden, wantSigningCalls: 1},
		{name: "unexpired batch grant is forbidden", failure: http.StatusForbidden},
		{name: "individual grant holds the last slot", individual: true, failure: http.StatusServiceUnavailable, wantSigningCalls: 1},
		{name: "individual grant was already claimed", individual: true, claimed: true, failure: http.StatusServiceUnavailable, wantSigningCalls: 2},
		{name: "individual signing response arrives after expiry", individual: true, expiredResponse: true, wantSigningCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var unclaimed atomic.Bool
			var originalGETs, signingCalls atomic.Int32
			var expiresAt atomic.Pointer[time.Time]
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				grant := func(path string) api.ObjectSignedRequest {
					expiry := time.Now().Add(time.Minute)
					if path == "/data/1" {
						switch {
						case tc.expires:
							expiry = time.Now().Add(time.Second)
							expiresAt.Store(&expiry)
						case tc.expiredResponse:
							expiry = time.Now().Add(-time.Second)
							unclaimed.Store(false)
						}
					}
					return api.ObjectSignedRequest{Method: http.MethodGet, URL: "http://" + r.Host + path, ExpiresAt: expiry}
				}
				switch r.URL.Path {
				case prefix + "/download-plan/parts":
					var request api.ObjectDownloadPartBatchRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Parts) == 0 || request.RecoveryToken == "" {
						t.Error("expected a recoverable signing batch")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					number := request.Parts[0].PartNumber
					unclaimed.Store(true)
					_ = json.NewEncoder(w).Encode(api.ObjectDownloadPartBatch{Parts: []api.ObjectDownloadSignedPart{{
						PartNumber: number, Signed: grant("/data/" + strconv.Itoa(int(number))),
					}}})
					return
				case prefix + "/download-plan/parts/release":
					unclaimed.Store(false)
					_ = json.NewEncoder(w).Encode(api.ObjectDownloadPartBatchRelease{})
					return
				case prefix + "/signed-url":
					var request api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.IfMatch != etag ||
						request.PartNumber == nil || *request.PartNumber != 1 {
						t.Error("part signing request changed the selected revision or part")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if signingCalls.Add(1) == 1 && tc.individual {
						unclaimed.Store(true)
						_ = json.NewEncoder(w).Encode(grant("/data/1"))
						return
					}
					if unclaimed.Load() {
						api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict", LimitKind: "active_url_capabilities"})
						return
					}
					_ = json.NewEncoder(w).Encode(grant("/replacement"))
					return
				case "/data/1":
					if originalGETs.Add(1) == 1 {
						if tc.expires {
							if err := waitBucketTransfer(r.Context(), time.Until(*expiresAt.Load())); err != nil {
								return
							}
						}
						unclaimed.Store(!tc.claimed && !tc.expires)
						w.WriteHeader(tc.failure)
						return
					}
					if tc.claimed {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				case "/data/2", "/replacement":
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				index := 0
				if r.URL.Path == "/data/2" {
					index = 1
				}
				unclaimed.Store(false)
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/2", index, index))
				w.Header().Set("Content-Length", "1")
				w.Header().Set("X-Amz-Mp-Parts-Count", "2")
				w.Header().Set("X-Amz-Checksum-Sha256", manifest.Parts[index].ChecksumSHA256)
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, body[index:index+1])
			}))
			defer server.Close()

			client := api.NewClient(server.URL, "fixture")
			plan := bucketDownloadPlan{ETag: etag, Size: 2, Manifest: manifest, proofs: &bucketDownloadProofCache{
				client: client, expires: time.Now().Add(time.Minute), proofs: []string{"one", "two"}, batchRecovery: true,
			}}
			file, err := os.CreateTemp(t.TempDir(), "parts")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			queue := &bucketDownloadQueue{whole: bucketDownloadWorkParts(plan)}
			options := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 2}
			wantBody := body
			if tc.individual {
				options.parallel = 1
				queue.whole = queue.whole[:1]
				wantBody = body[:1]
			}
			err = transferBucketDownloadQueue(ctx, client, options, file, plan, queue, nil)
			if tc.failure == http.StatusForbidden && !tc.expires {
				if !errors.Is(err, errBucketPartForbidden) || signingCalls.Load() != 0 || originalGETs.Load() != 1 {
					t.Fatalf("unexpired URL rejection got %v, signing calls %d, original GETs %d", err, signingCalls.Load(), originalGETs.Load())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantOriginalGETs := int32(2)
			switch {
			case tc.expires:
				wantOriginalGETs = 1
			case tc.expiredResponse:
				wantOriginalGETs = 0
			}
			got, err := os.ReadFile(file.Name())
			if err != nil || string(got) != wantBody || originalGETs.Load() != wantOriginalGETs || signingCalls.Load() != tc.wantSigningCalls || unclaimed.Load() {
				t.Fatalf("downloaded %q, read error %v, original GETs %d, individual signing calls %d, unclaimed grant %t",
					got, err, originalGETs.Load(), signingCalls.Load(), unclaimed.Load())
			}
		})
	}
}

func TestBucketDownloadPartBatches(t *testing.T) {
	const etag = `"selected"`
	const partCount, partSize, workers = 40, 2, 8
	layout := make([]objectchecksum.Part, 0, partCount)
	plan := api.ObjectDownloadPlan{ETag: etag, SizeBytes: partCount * partSize, ExpiresAt: time.Now().Add(time.Minute)}
	var object strings.Builder
	for i := 1; i <= partCount; i++ {
		content := fmt.Sprintf("%02d", i)
		object.WriteString(content)
		sum := sha256.Sum256([]byte(content))
		checksum := base64.StdEncoding.EncodeToString(sum[:])
		layout = append(layout, objectchecksum.Part{Number: int32(i), Size: partSize, Value: checksum})
		plan.Manifest.Parts = append(plan.Manifest.Parts, api.ObjectMultipartDownloadPart{
			PartNumber: int32(i), SizeBytes: partSize, ChecksumSHA256: checksum,
		})
		plan.PartProofs = append(plan.PartProofs, fmt.Sprintf("proof-%d", i))
	}
	fullBody := object.String()
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, layout)
	if err != nil {
		t.Fatal(err)
	}
	plan.Manifest.ChecksumSHA256 = composite.Value

	for _, tc := range []struct {
		name       string
		slots      int
		maxBatches int32
		verified   []int
		slowFirst  bool
		quotaHold  time.Duration
	}{
		{name: "eight workers", slots: workers, maxBatches: 6},
		{name: "two available slots", slots: 2, maxBatches: 22},
		{name: "resume skips verified parts", slots: workers, maxBatches: 6, verified: []int{1, 3, 40}},
		{name: "refill while first part is still streaming", slots: workers, maxBatches: 7, slowFirst: true},
		{name: "URL slot opens after five seconds", slots: 1, maxBatches: partCount, quotaHold: 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bucket := uuid.NewString()
			controlPath := "/v1/apps/demo/buckets/" + bucket + "/download-plan"
			var plans, attempts, batches, reserved atomic.Int32
			var quotaStart, lastDenial atomic.Pointer[time.Time]
			var reads [partCount]atomic.Int32
			firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
			completed := make([]bool, partCount)
			for _, number := range tc.verified {
				completed[number-1] = true
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == controlPath:
					plans.Add(1)
					var request api.ObjectDownloadPlanRequest
					if json.NewDecoder(r.Body).Decode(&request) != nil || request.Key != "key" {
						t.Error("unexpected plan request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_ = json.NewEncoder(w).Encode(plan)

				case r.Method == http.MethodPost && r.URL.Path == controlPath+"/parts":
					attempt := attempts.Add(1)
					var request api.ObjectDownloadPartBatchRequest
					if json.NewDecoder(r.Body).Decode(&request) != nil || request.Key != "key" ||
						request.IfMatch != etag || request.ExpiresIn != bucketDownloadURLTTL ||
						len(request.Parts) == 0 || len(request.Parts)+int(reserved.Load()) > workers {
						t.Error("signing request exceeded available workers or changed the selected revision")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					slots := tc.slots - int(reserved.Load())
					if tc.quotaHold > 0 {
						now := time.Now()
						if attempt == 1 {
							quotaStart.Store(&now)
						}
						if previous := lastDenial.Load(); previous != nil && now.Sub(*previous) < time.Second {
							t.Error("refill retried before the server hint")
						}
						if now.Sub(*quotaStart.Load()) < tc.quotaHold {
							slots = 0
							lastDenial.Store(&now)
						}
					}
					if slots == 0 {
						w.Header().Set("Retry-After", "1")
						api.WriteProblem(w, &api.Problem{
							Status: http.StatusConflict, Code: "object_storage_conflict", LimitKind: "active_url_capabilities",
						})
						return
					}
					result := api.ObjectDownloadPartBatch{}
					for i, part := range request.Parts {
						n := int(part.PartNumber)
						if n < 1 || n > partCount || completed[n-1] || reads[n-1].Load() != 0 || part.Proof != plan.PartProofs[n-1] {
							t.Errorf("unexpected part requested for signing: %d", n)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						if i < slots {
							result.Parts = append(result.Parts, api.ObjectDownloadSignedPart{
								PartNumber: part.PartNumber,
								Signed: api.ObjectSignedRequest{
									Method: http.MethodGet, URL: "http://" + r.Host + "/object?partNumber=" + strconv.Itoa(n),
									Headers:   map[string]string{"If-Match": etag, "X-Amz-Checksum-Mode": "ENABLED"},
									ExpiresAt: time.Now().Add(time.Minute),
								},
							})
						}
					}
					batches.Add(1)
					reserved.Add(int32(len(result.Parts)))
					_ = json.NewEncoder(w).Encode(result)

				case r.Method == http.MethodGet && r.URL.Path == "/object":
					n, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
					if err != nil || n < 1 || n > partCount || r.Header.Get("If-Match") != etag ||
						r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Error("unexpected signed data request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					start, end := (n-1)*partSize, n*partSize
					if reads[n-1].Add(1) != 1 {
						t.Errorf("part %d was read more than once", n)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					releaseSlot := sync.OnceFunc(func() { reserved.Add(-1) })
					defer releaseSlot()
					w.Header().Set("ETag", etag)
					w.Header().Set("Content-Length", strconv.Itoa(partSize))
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(fullBody)))
					w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(partCount))
					w.Header().Set("X-Amz-Checksum-Sha256", layout[n-1].Value)
					w.WriteHeader(http.StatusPartialContent)
					if tc.slowFirst {
						switch n {
						case 1:
							_, _ = io.WriteString(w, fullBody[start:start+1])
							w.(http.Flusher).Flush()
							start++
							close(firstStarted)
							select {
							case <-releaseFirst:
							case <-r.Context().Done():
								return
							}
						case workers + 1:
							select {
							case <-firstStarted:
								close(releaseFirst)
							case <-r.Context().Done():
								return
							}
						}
					}
					// The simulated gateway frees the slot as it hands off the final bytes.
					releaseSlot()
					_, _ = io.WriteString(w, fullBody[start:end])

				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			destination := filepath.Join(t.TempDir(), "destination")
			o, err := parseBucketTransfer([]string{"download", "demo", bucket, "key", destination, "--parallel", strconv.Itoa(workers)})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client := api.NewClient(server.URL, "fixture-token")
			if len(tc.verified) == 0 {
				if _, err := runBucketTransfer(ctx, client, o); err != nil {
					t.Fatal(err)
				}
			} else {
				file, err := os.Create(destination)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				for _, number := range tc.verified {
					start := (number - 1) * partSize
					if _, err := file.WriteAt([]byte(fullBody[start:start+partSize]), int64(start)); err != nil {
						t.Fatal(err)
					}
				}
				selected, err := planBucketDownload(ctx, client, o, etag)
				if err != nil {
					t.Fatal(err)
				}
				if err := transferBucketParts(ctx, client, o, file, selected, completed, nil); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(destination)
			if err != nil || string(got) != fullBody {
				t.Fatalf("download returned %q, error %v", got, err)
			}
			minBatches := int32((partCount - len(tc.verified) + tc.slots - 1) / tc.slots)
			if tc.slowFirst {
				// The first refill can grant at most seven parts while part 1 holds its slot.
				minBatches++
			}
			if plans.Load() != 1 || batches.Load() < minBatches || batches.Load() > tc.maxBatches || reserved.Load() != 0 {
				t.Fatalf("got %d plans, %d batches and %d reserved grants, want 1 plan, %d–%d batches and 0 grants",
					plans.Load(), batches.Load(), reserved.Load(), minBatches, tc.maxBatches)
			}
			if tc.quotaHold > 0 {
				refusals := attempts.Load() - batches.Load()
				elapsed := time.Since(*quotaStart.Load())
				if elapsed >= 10*time.Second || refusals < 1 || refusals > 5 {
					t.Fatalf("download took %s with %d requests while the quota was full", elapsed, refusals)
				}
				t.Logf("download completed in %s after %d full-quota responses", elapsed.Round(time.Millisecond), refusals)
			}
			t.Logf("%d signing requests for %d parts (%d successful batches)", attempts.Load(), partCount-len(tc.verified), batches.Load())
			for i := range reads {
				want := int32(1)
				if completed[i] {
					want = 0
				}
				if count := reads[i].Load(); count != want {
					t.Errorf("part %d was read %d times, want %d", i+1, count, want)
				}
			}
		})
	}
}

func TestBucketDownloadRetainsReusablePartURLAfterShortBody(t *testing.T) {
	t.Run("legacy plan", func(t *testing.T) { testBucketDownloadReusablePartURL(t, false) })
	t.Run("range plan with proofless fallback", func(t *testing.T) { testBucketDownloadReusablePartURL(t, true) })
}

func testBucketDownloadReusablePartURL(t *testing.T, rangePlan bool) {
	t.Helper()
	const etag, body = `"selected"`, "ab"
	sum := sha256.Sum256([]byte(body))
	part := api.ObjectMultipartDownloadPart{PartNumber: 1, SizeBytes: 2, ChecksumSHA256: base64.StdEncoding.EncodeToString(sum[:])}
	var proofCalls, signingCalls, gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/signed-url") {
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.PartResumeRange != nil {
				api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict", LimitKind: "active_url_capabilities"})
				return
			}
			if r.Header.Get(api.ObjectDownloadPartProofHeader) != "" {
				proofCalls.Add(1)
				api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_download_plan_unavailable"})
				return
			}
			if signingCalls.Add(1) > 1 {
				api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict", LimitKind: "active_url_capabilities"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: http.MethodGet, URL: "http://" + r.Host + "/data", ExpiresAt: time.Now().Add(time.Minute),
			})
			return
		}
		if r.URL.Path != "/data" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Length", "2")
		w.Header().Set("Content-Range", "bytes 0-1/2")
		w.Header().Set("X-Amz-Mp-Parts-Count", "1")
		w.Header().Set("X-Amz-Checksum-Sha256", part.ChecksumSHA256)
		w.WriteHeader(http.StatusPartialContent)
		if gets.Add(1) == 1 {
			_, _ = io.WriteString(w, body[:1])
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	file, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	plan := bucketDownloadPlan{ETag: etag, Size: 2, Manifest: &api.ObjectMultipartDownloadChecksum{Parts: []api.ObjectMultipartDownloadPart{part}}}
	options := bucketTransferOptions{app: "demo", bucket: "bucket", key: "key", parallel: 1}
	client := api.NewClient(server.URL, "fixture")
	var wantProofCalls int32
	if rangePlan {
		plan.partRangeRetries = true
		plan.proofs = &bucketDownloadProofCache{client: client, proofs: []string{"proof"}, expires: time.Now().Add(time.Minute)}
		wantProofCalls = 1
	}
	if err := transferBucketParts(ctx, client, options, file, plan, nil, nil); err != nil {
		t.Fatalf("reusable grant held the last slot after the body ended early: %v; GETs=%d signing requests=%d", err, gets.Load(), signingCalls.Load())
	}
	if downloaded, err := os.ReadFile(file.Name()); err != nil || string(downloaded) != body || gets.Load() != 2 || signingCalls.Load() != 1 || proofCalls.Load() != wantProofCalls {
		t.Fatalf("downloaded %q; error=%v GETs=%d signing requests=%d proof requests=%d", downloaded, err, gets.Load(), signingCalls.Load(), proofCalls.Load())
	}
}
