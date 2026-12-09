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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func TestBucketUploadParallelResumesUnconfirmedParts(t *testing.T) {
	t.Run("ETag", func(t *testing.T) { testBucketUploadParallelResume(t, false, false) })
	t.Run("SHA256", func(t *testing.T) { testBucketUploadParallelResume(t, true, false) })
}

func TestBucketUploadParallelRetriesThrottleAndRecoversLostAck(t *testing.T) {
	testBucketUploadParallelResume(t, true, true)
}

func testBucketUploadParallelResume(t *testing.T, verified, recoverInProcess bool) {
	t.Helper()
	const source, key, app = "abcdefghijkl", "key", "demo"
	const workers, partSize = 4, 3
	const checksumHeader = "X-Amz-Checksum-Sha256"
	bucket := uuid.NewString()
	var partChecksums [workers]string
	var algorithm, composite, ifNoneMatch string
	if verified {
		algorithm = "SHA256"
		ifNoneMatch = "*"
		hash := sha256.New()
		for i := range partChecksums {
			digest := sha256.Sum256([]byte(source[i*partSize : (i+1)*partSize]))
			partChecksums[i] = base64.StdEncoding.EncodeToString(digest[:])
			_, _ = hash.Write(digest[:])
		}
		composite = base64.StdEncoding.EncodeToString(hash.Sum(nil)) + "-4"
	}
	session := api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: key, SizeBytes: int64(len(source)), PartSizeBytes: partSize,
		PartCount: workers, ContentType: "application/octet-stream", State: "active", ExpiresAt: time.Now().Add(time.Hour),
		ChecksumAlgorithm: algorithm, IfNoneMatch: ifNoneMatch,
	}
	catalog := "/v1/apps/" + app + "/buckets"
	collection := catalog + "/" + bucket + "/multipart-uploads"
	upload := collection + "/" + session.ID
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	initialPUT, resumedPUT := make(chan int, workers), make(chan int, workers)
	acknowledge := [...]chan struct{}{make(chan struct{}), make(chan struct{})}
	finishInitial := make(chan struct{})
	finishResumed := make(chan struct{})
	var mu sync.Mutex
	var partBodies [workers][]byte
	var writes [workers]int
	var grants [workers]int
	var signingThrottled bool
	var waitUntil time.Time
	var created, completed int
	var corruptPartProof bool
	var completedBody []byte
	partETag := func(part int) string { return fmt.Sprintf("\"part-%d\"", part) }

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{
				Enabled: true, MaxSinglePutBytes: partSize, MaxUploadBytes: 32,
				Items: []api.ObjectBucket{{ID: bucket, MultipartChecksumSHA256: verified, ConditionalMultipart: verified}},
			})
		case r.Method == http.MethodPost && r.URL.Path == collection:
			var req api.CreateObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != key || req.SizeBytes != int64(len(source)) || req.ChecksumAlgorithm != algorithm || req.IfNoneMatch != ifNoneMatch {
				t.Error("invalid multipart creation", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			created++
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload:
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload+"/parts":
			mu.Lock()
			defer mu.Unlock()
			list := api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}
			if recoverInProcess && (r.URL.Query().Get("part_number_marker") != "3" || r.URL.Query().Get("limit") != "1") {
				t.Error("expected a bounded lookup of part 4", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for i, body := range partBodies {
				if body != nil && (!recoverInProcess || i == 3) {
					checksum := partChecksums[i]
					if corruptPartProof && i == 3 {
						checksum = partChecksums[0]
					}
					list.Items = append(list.Items, api.ObjectMultipartPart{
						PartNumber: int32(i + 1), ETag: partETag(i + 1), SizeBytes: int64(len(body)), ChecksumSHA256: checksum,
					})
				}
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, upload+"/parts/") && strings.HasSuffix(r.URL.Path, "/signed-url"):
			raw := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, upload+"/parts/"), "/signed-url")
			part, err := strconv.Atoi(raw)
			if err != nil || part < 1 || part > workers {
				t.Error("unexpected part to sign", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var req api.ObjectMultipartPartSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChecksumSHA256 != partChecksums[part-1] {
				t.Error("multipart part signing used the wrong checksum", part, req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headers := map[string]string{}
			if verified {
				headers[strings.ToLower(checksumHeader)] = req.ChecksumSHA256
			}
			mu.Lock()
			if recoverInProcess && part == 1 && !signingThrottled {
				signingThrottled = true
				mu.Unlock()
				api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_limit", LimitKind: "active_url_capabilities"})
				return
			}
			grants[part-1]++
			grant := grants[part-1]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: fmt.Sprintf("http://%s/provider?part=%d&grant=%d", r.Host, part, grant), Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute), Headers: headers,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/provider":
			part, err := strconv.Atoi(r.URL.Query().Get("part"))
			if err != nil || part < 1 || part > workers || r.Header.Get("Authorization") != "" {
				t.Error("unexpected provider part request", part, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != source[(part-1)*partSize:part*partSize] || r.Header.Get(checksumHeader) != partChecksums[part-1] {
				t.Error("incorrect staged part bytes", part, string(body), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			writes[part-1]++
			attempt := writes[part-1]
			if r.URL.Query().Get("grant") != strconv.Itoa(attempt) || recoverInProcess && part == 3 && attempt > 1 && time.Now().Before(waitUntil) {
				t.Error("part retry reused a grant or ignored Retry-After", part, attempt)
			}
			// Part 3 is interrupted before the provider stores it. Part 4 is
			// stored, but the CLI is killed before receiving its ETag.
			if part != 3 || attempt > 1 {
				partBodies[part-1] = body
			}
			mu.Unlock()
			if attempt == 1 {
				initialPUT <- part
				if recoverInProcess {
					select {
					case <-finishInitial:
					case <-r.Context().Done():
						return
					}
					switch part {
					case 3:
						mu.Lock()
						waitUntil = time.Now().Add(time.Second)
						mu.Unlock()
						w.Header().Set(objectstorage.MultipartPartRetryHeader, objectstorage.MultipartPartRetryBeforeWrite)
						w.Header().Set("Retry-After", "1")
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					case 4:
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
						return
					}
				} else if part > 2 {
					<-r.Context().Done()
					return
				} else {
					select {
					case <-acknowledge[part-1]:
					case <-r.Context().Done():
						return
					}
				}
			} else {
				resumedPUT <- part
				select {
				case <-finishResumed:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("ETag", partETag(part))
			if verified {
				w.Header().Set(checksumHeader, partChecksums[part-1])
			}
		case r.Method == http.MethodPost && r.URL.Path == upload+"/complete":
			var req api.CompleteObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Parts) != workers {
				t.Error("invalid completion manifest", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for i, part := range req.Parts {
				if part.PartNumber != int32(i+1) || part.ETag != partETag(i+1) || part.ChecksumSHA256 != partChecksums[i] || partBodies[i] == nil {
					t.Error("completion did not use ordered part acknowledgments", req.Parts)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			completed++
			session.State, session.ETag = "completed", "\"whole\""
			session.ChecksumSHA256 = composite
			completedBody = bytes.Join(partBodies[:], nil)
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodPost && r.URL.Path == catalog+"/"+bucket+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != key || req.Method != http.MethodGet {
				t.Error("invalid download signing", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{URL: "http://" + r.Host + "/provider/object", Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute)})
		case r.Method == http.MethodGet && r.URL.Path == "/provider/object":
			mu.Lock()
			defer mu.Unlock()
			if completedBody == nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("ETag", session.ETag)
			_, _ = w.Write(completedBody)
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer func() { cancel(); server.Close() }()

	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "parallel-upload-fixture-token")
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	file := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := bucketUploadCheckpointPath(server.URL, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := func(action, path string, flags ...string) (*exec.Cmd, <-chan struct{}, *bytes.Buffer) {
		t.Helper()
		args := append([]string{"-test.run=^TestBucketUploadParallelProcess$", "--", "bucket", action, app, bucket, key, path}, flags...)
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Env = append(os.Environ(), "GREGALE_TEST_PARALLEL_UPLOAD_STATE_HOME="+stateHome)
		output := new(bytes.Buffer)
		cmd.Stdout, cmd.Stderr = output, output
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stopped := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(stopped)
		}()
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			<-stopped
		})
		return cmd, stopped, output
	}
	waitForPUTs := func(received <-chan int, stopped <-chan struct{}, output *bytes.Buffer, expected ...int) {
		t.Helper()
		want := make(map[int]bool, len(expected))
		for _, number := range expected {
			want[number] = true
		}
		for len(want) != 0 {
			select {
			case number := <-received:
				if !want[number] {
					t.Fatal("unexpected provider write", number, want)
				}
				delete(want, number)
			case <-stopped:
				t.Fatalf("upload stopped before PUTs %v arrived:\n%s", want, output)
			case <-ctx.Done():
				t.Fatal("PUTs did not arrive concurrently", want, ctx.Err())
			}
		}
	}
	flags := []string{"--parallel", "4"}
	if verified {
		flags = append(flags, "--checksum", "sha256", "--if-none-match", "*")
	}
	first, stopped, output := start("upload", file, flags...)
	waitForPUTs(initialPUT, stopped, output, 1, 2, 3, 4)
	checkCompleted := func(cmd *exec.Cmd, stopped <-chan struct{}, output *bytes.Buffer, wantWrites [workers]int) {
		t.Helper()
		select {
		case <-stopped:
			if !cmd.ProcessState.Success() || !strings.Contains(output.String(), "completed") || !strings.Contains(output.String(), session.ID) {
				t.Fatalf("CLI did not finish the original upload:\n%s", output)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		destination := filepath.Join(t.TempDir(), "downloaded.bin")
		download, downloaded, message := start("download", destination)
		<-downloaded
		if !download.ProcessState.Success() {
			t.Fatalf("could not download the completed object:\n%s", message)
		}
		if body, err := os.ReadFile(destination); err != nil || string(body) != source {
			t.Fatal("completed object differs from source", string(body), err)
		}
		mu.Lock()
		defer mu.Unlock()
		if created != 1 || completed != 1 || writes != wantWrites || grants != wantWrites {
			t.Fatal("transfer repeated a confirmed part or changed the session", created, completed, writes, grants)
		}
		for _, suffix := range []string{".part", ".part-1", ".part-2", ".part-3", ".part-4"} {
			if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
				t.Fatal("completed upload left staged data", suffix, err)
			}
		}
	}
	if recoverInProcess {
		close(finishInitial)
		waitForPUTs(resumedPUT, stopped, output, 3)
		close(finishResumed)
		checkCompleted(first, stopped, output, [workers]int{1, 1, 2, 1})
		return
	}
	waitForAcknowledgment := func(number int) bucketUploadCheckpoint {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			cp, err := loadBucketUploadCheckpoint(path)
			if err != nil {
				t.Fatal(err)
			}
			// The worker removes its staged file after persisting the ETag.
			_, stageErr := os.Lstat(fmt.Sprintf("%s.part-%d", path, number))
			if cp.Parts[number-1].ETag == partETag(number) && os.IsNotExist(stageErr) {
				return cp
			}
			select {
			case <-ticker.C:
			case <-stopped:
				t.Fatalf("upload stopped before saving part %d:\n%s", number, output)
			case <-ctx.Done():
				t.Fatal("part acknowledgment was not durable", number, ctx.Err())
			}
		}
	}
	close(acknowledge[1])
	if cp := waitForAcknowledgment(2); cp.Parts[0].ETag != "" {
		t.Fatal("part 1 was acknowledged before its response")
	}
	close(acknowledge[0])
	pending := waitForAcknowledgment(1)
	if pending.Parts[1].ETag != partETag(2) || pending.Phase != "uploading" || pending.UploadID != session.ID || pending.ChecksumAlgorithm != algorithm || pending.IfNoneMatch != ifNoneMatch {
		t.Fatal("part 1 overwrote the out-of-order acknowledgment", pending)
	}
	for i := 2; i < workers; i++ {
		if p := pending.Parts[i]; !p.Attempted || p.ETag != "" {
			t.Fatal("in-flight part was not checkpointed as unconfirmed", i+1, p)
		}
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-stopped
	for _, number := range []int{3, 4} {
		if _, err := os.Stat(fmt.Sprintf("%s.part-%d", path, number)); err != nil {
			t.Fatal("interrupted transfer did not leave its staged part", number, err)
		}
	}
	if err := os.WriteFile(path+".part", []byte("interrupted legacy staging file"), 0600); err != nil {
		t.Fatal(err)
	}

	wantResent := []int{3, 4}
	wantWrites := [workers]int{1, 1, 2, 2}
	if verified {
		mu.Lock()
		corruptPartProof = true
		mu.Unlock()
		rejected, exited, message := start("upload", file, "--resume", session.ID)
		<-exited
		if rejected.ProcessState.Success() || !strings.Contains(message.String(), "provider checksum for part 4 differs") {
			t.Fatalf("resume accepted a mismatched provider checksum:\n%s", message)
		}
		mu.Lock()
		corruptPartProof = false
		mu.Unlock()
		wantResent, wantWrites = []int{3}, [workers]int{1, 1, 2, 1}
	}
	resume, resumed, result := start("upload", file, "--resume", session.ID, "--parallel", "2")
	waitForPUTs(resumedPUT, resumed, result, wantResent...)
	if verified {
		cp, err := loadBucketUploadCheckpoint(path)
		if err != nil || cp.Parts[3].ETag != partETag(4) {
			t.Fatal("recovered ETag was not saved before retrying the missing part", cp, err)
		}
	}
	close(finishResumed)
	checkCompleted(resume, resumed, result, wantWrites)
}

func TestBucketUploadParallelProcess(t *testing.T) {
	stateHome := os.Getenv("GREGALE_TEST_PARALLEL_UPLOAD_STATE_HOME")
	if stateHome == "" {
		return
	}
	// TestMain gives each child a fresh state directory. Share the parent's
	// checkpoint directory so a later process can resume the same upload.
	t.Setenv("XDG_STATE_HOME", stateHome)
	for i, arg := range os.Args {
		if arg == "--" {
			if code := run(os.Args[i+1:]); code != 0 {
				t.Fatalf("CLI returned %d", code)
			}
			return
		}
	}
	t.Fatal("missing CLI arguments")
}
