package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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

func TestBucketDownloadPartialCheckpointAfterKill(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		partSize, interrupted int64
		damaged               bool
	}{
		{name: "reuse a 768 MiB prefix", partSize: 1 << 30, interrupted: 800 << 20},
		{name: "replace a damaged prefix", partSize: 96 << 20, interrupted: 80 << 20, damaged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBucketDownloadPartialCheckpointAfterKill(t, tc.partSize, tc.interrupted, tc.damaged)
		})
	}
}

func testBucketDownloadPartialCheckpointAfterKill(t *testing.T, partSize, interrupted int64, damaged bool) {
	const etag = "\"selected\""
	const largePart = 2
	sizes := [...]int64{4, partSize, 4, 4}
	var offsets [len(sizes) + 1]int64
	parts := make([]objectchecksum.Part, len(sizes))
	manifest := api.ObjectMultipartDownloadChecksum{}
	proofs := []string{"first-proof", "large-proof", "third-proof", "last-proof"}
	for i, size := range sizes {
		offsets[i+1] = offsets[i] + size
		digest := sha256.New()
		if _, err := writeBucketDownloadTestBytes(digest, size, byte(i+1)); err != nil {
			t.Fatal(err)
		}
		hash := base64.StdEncoding.EncodeToString(digest.Sum(nil))
		parts[i] = objectchecksum.Part{Number: int32(i + 1), Size: size, Value: hash}
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{PartNumber: int32(i + 1), SizeBytes: size, ChecksumSHA256: hash})
	}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ChecksumSHA256 = composite.Value
	total := offsets[len(sizes)]
	savedSize := interrupted / bucketDownloadCheckpointInterval * bucketDownloadCheckpointInterval
	suffix := api.ObjectDownloadPartResumeRange{Start: offsets[1] + savedSize, End: offsets[2] - 1}
	var restarted atomic.Bool
	var reads [len(sizes)]atomic.Int32
	var rangeReads, batchSigns atomic.Int32
	var retryBytes atomic.Int64
	firstSent := make(chan struct{})
	retryDone := make(chan struct{}, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sign := func(number int32, interval *api.ObjectDownloadPartResumeRange) api.ObjectSignedRequest {
			url := "http://" + r.Host + "/object"
			headers := map[string]string{"If-Match": etag}
			if interval != nil {
				headers["Range"] = interval.RangeHeader()
			} else {
				url += "?partNumber=" + strconv.Itoa(int(number))
				headers["X-Amz-Checksum-Mode"] = "ENABLED"
			}
			return api.ObjectSignedRequest{URL: url, Method: http.MethodGet, Headers: headers, ExpiresAt: time.Now().Add(time.Minute)}
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download-plan"):
			_ = json.NewEncoder(w).Encode(api.ObjectDownloadPlan{
				ETag: etag, SizeBytes: total, Manifest: manifest, PartProofs: proofs,
				ExpiresAt: time.Now().Add(time.Minute), PartRangeRetries: true,
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download-plan/parts"):
			var request api.ObjectDownloadPartBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.IfMatch != etag || len(request.Parts) == 0 {
				t.Error("invalid full-part batch request", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			batchSigns.Add(1)
			var grants api.ObjectDownloadPartBatch
			for _, part := range request.Parts {
				if part.PartNumber < 3 || part.PartNumber > int32(len(sizes)) || part.Proof != proofs[part.PartNumber-1] {
					t.Error("batch requested a saved part", part)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				grants.Parts = append(grants.Parts, api.ObjectDownloadSignedPart{PartNumber: part.PartNumber, Signed: sign(part.PartNumber, nil)})
			}
			_ = json.NewEncoder(w).Encode(grants)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/signed-url"):
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.ValidSignedPartRead() ||
				request.IfMatch != etag || *request.PartNumber > int32(len(sizes)) ||
				r.Header.Get(api.ObjectDownloadPartProofHeader) != proofs[*request.PartNumber-1] {
				t.Error("invalid part signing request", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if interval := request.PartResumeRange; interval != nil &&
				(!restarted.Load() || *request.PartNumber != largePart || *interval != suffix || damaged) {
				t.Error("signed unexpected part range", interval)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(sign(*request.PartNumber, request.PartResumeRange))
		case r.Method == http.MethodGet && r.URL.Path == "/object" && r.Header.Get("If-Match") == etag:
			number, start := largePart, suffix.Start
			if interval := r.Header.Get("Range"); interval == "" {
				number, _ = strconv.Atoi(r.URL.Query().Get("partNumber"))
				if number < 1 || number > len(sizes) {
					t.Error("unexpected part number", number)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				start = offsets[number-1]
				w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(len(sizes)))
				w.Header().Set("X-Amz-Checksum-Sha256", parts[number-1].Value)
			} else if interval != suffix.RangeHeader() || r.URL.Query().Has("partNumber") {
				t.Error("requested unexpected range", interval)
				w.WriteHeader(http.StatusBadRequest)
				return
			} else {
				rangeReads.Add(1)
			}
			attempt := reads[number-1].Add(1)
			length := offsets[number] - start
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, offsets[number]-1, total))
			w.WriteHeader(http.StatusPartialContent)
			if number == largePart && attempt == 1 {
				if n, err := writeBucketDownloadTestBytes(w, interrupted, byte(number)); err != nil || n != interrupted {
					t.Error("could not stage the interruption", n, err)
					return
				}
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Error(err)
					return
				}
				close(firstSent)
				<-r.Context().Done()
				return
			}
			n, err := writeBucketDownloadTestBytes(w, length, byte(number))
			if err != nil {
				t.Error(err)
			}
			if number == largePart {
				retryBytes.Add(n)
				select {
				case retryDone <- struct{}{}:
				default:
				}
			}
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	destination := filepath.Join(dir, "destination")
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "resume-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	bucket := uuid.NewString()
	command := func(workers string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBucketDownloadResumeProcess$", "--",
			"bucket", "download", "demo", bucket, "key", destination, "--parallel", workers, "--resume")
		cmd.Env = append(os.Environ(), "GREGALE_TEST_DOWNLOAD_RESUME=1")
		return cmd
	}
	first := command("1")
	var output bytes.Buffer
	first.Stdout, first.Stderr = &output, &output
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		_ = first.Wait()
		close(stopped)
	}()
	defer func() {
		_ = first.Process.Kill()
		<-stopped
	}()
	select {
	case <-firstSent:
	case <-stopped:
		t.Fatalf("first CLI exited before the interruption:\n%s", &output)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	states, err := filepath.Glob(filepath.Join(dir, ".gregale-download-*"))
	if err != nil || len(states) != 1 {
		t.Fatal("missing checkpoint directory", states, err)
	}
	stage := filepath.Join(states[0], downloadCheckpointData)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, err := os.Stat(stage); err == nil && info.Size() == offsets[1]+interrupted {
			break
		}
		select {
		case <-ticker.C:
		case <-stopped:
			t.Fatalf("CLI stopped before saving the prefix:\n%s", &output)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("interrupted download published its output", err)
	}
	saved, err := os.ReadFile(filepath.Join(states[0], downloadCheckpointPartial))
	var prefixes map[int32]bucketDownloadPartPrefix
	if err != nil || json.Unmarshal(saved, &prefixes) != nil || len(prefixes) != 1 || prefixes[largePart].Size != savedSize {
		t.Fatal("unexpected saved prefix", string(saved), err)
	}
	// A stale temporary file must not displace the last committed record.
	if err := os.WriteFile(filepath.Join(states[0], downloadCheckpointPartialTemp), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	wantBytes, wantRanges := partSize-savedSize, int32(1)
	if damaged {
		file, err := os.OpenFile(stage, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteAt([]byte{9}, offsets[1])
		if closeErr := file.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		wantBytes, wantRanges = partSize, 0
	}

	restarted.Store(true)
	if result, err := command("2").CombinedOutput(); err != nil || !bytes.Contains(result, []byte("completed")) {
		t.Fatalf("restart did not publish the object: %v\n%s", err, result)
	}
	select {
	case <-retryDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if retryBytes.Load() != wantBytes || rangeReads.Load() != wantRanges || batchSigns.Load() == 0 {
		t.Fatal("unexpected restart transfers", retryBytes.Load(), rangeReads.Load(), batchSigns.Load())
	}
	for i, want := range []int32{1, 2, 1, 1} {
		if got := reads[i].Load(); got != want {
			t.Fatal("unexpected number of reads for part", i+1, got)
		}
	}
	file, err := openCustomerFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	for i, part := range parts {
		digest := sha256.New()
		if _, err := io.CopyN(digest, file, part.Size); err != nil || base64.StdEncoding.EncodeToString(digest.Sum(nil)) != part.Value {
			t.Fatal("published data differs at part", i+1, err)
		}
	}
	if _, err := file.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("unexpected data after the last part", err)
	}
	if _, err := os.Stat(states[0]); !os.IsNotExist(err) {
		t.Fatal("completed download left its checkpoint behind", err)
	}
}

func writeBucketDownloadTestBytes(w io.Writer, size int64, value byte) (int64, error) {
	block := bytes.Repeat([]byte{value}, 64<<10)
	var written int64
	for written < size {
		chunk := block[:min(int64(len(block)), size-written)]
		n, err := w.Write(chunk)
		written += int64(n)
		if err != nil {
			return written, err
		}
		if n != len(chunk) {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}
