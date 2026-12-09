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

type bucketDownloadRestartCase struct {
	name             string
	want             [3]int32
	force            bool
	damage           bool
	replace          bool
	versioned        bool
	purge            bool
	planned          bool
	expireFirstProof bool
}

func TestBucketDownloadResumeAfterKill(t *testing.T) {
	for _, tc := range []bucketDownloadRestartCase{
		{name: "reuse saved parts with refreshed proof", want: [3]int32{1, 1, 2}, planned: true, expireFirstProof: true},
		{name: "repair a saved part", want: [3]int32{1, 2, 2}, force: true, damage: true},
		{name: "reject a changed ETag", want: [3]int32{1, 1, 1}, force: true, replace: true, planned: true},
		{name: "resume the retained version after overwrite", want: [3]int32{1, 1, 2}, replace: true, versioned: true, planned: true},
		{name: "reject a removed version", want: [3]int32{1, 1, 1}, force: true, replace: true, versioned: true, purge: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBucketDownloadResumeAfterKill(t, tc)
		})
	}
}

const resumeTestObject = "abcDEFGhi"

func testBucketDownloadResumeAfterKill(t *testing.T, tc bucketDownloadRestartCase) {
	offsets := [...]int{0, 3, 7, len(resumeTestObject)}
	manifest := api.ObjectMultipartDownloadChecksum{}
	var parts []objectchecksum.Part
	for i, end := range offsets[1:] {
		body := resumeTestObject[offsets[i]:end]
		digest := sha256.Sum256([]byte(body))
		part := objectchecksum.Part{Number: int32(i + 1), Size: int64(len(body)), Value: base64.StdEncoding.EncodeToString(digest[:])}
		parts = append(parts, part)
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{PartNumber: part.Number, SizeBytes: part.Size, ChecksumSHA256: part.Value})
	}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ChecksumSHA256 = composite.Value

	const etag = `"original"`
	versionID := ""
	if tc.versioned {
		versionID = uuid.NewString()
	}
	var changed atomic.Bool
	var reads, signs [3]atomic.Int32
	var manifestRequests, planRequests, failoverSignatures atomic.Int32
	var quotaReached atomic.Bool
	interrupted := make(chan struct{})
	bucket := uuid.NewString()
	apiPath := "/v1/apps/demo/buckets/" + bucket
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == apiPath+"/download-plan" && tc.planned:
			planNumber := planRequests.Add(1)
			var request api.ObjectDownloadPlanRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != "key" || request.VersionID != versionID ||
				(versionID != "" || planNumber == 1) && request.IfMatch != "" || versionID == "" && planNumber > 1 && request.IfMatch != etag {
				t.Error("invalid plan request", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if changed.Load() && versionID == "" {
				api.WriteProblem(w, &api.Problem{Status: http.StatusPreconditionFailed, Code: "object_storage_precondition_failed"})
				return
			}
			manifestRequests.Add(1)
			proofs := make([]string, len(parts))
			for i := range proofs {
				proofs[i] = fmt.Sprintf("fixture-plan-%d-part-%d", planNumber, i+1)
			}
			_ = json.NewEncoder(w).Encode(api.ObjectDownloadPlan{
				ETag: etag, VersionID: versionID, SizeBytes: int64(len(resumeTestObject)),
				Manifest: manifest, PartProofs: proofs, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodHead && r.URL.Path == "/object":
			if tc.planned {
				t.Error("planned download issued a data HEAD")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			selected := r.URL.Query().Get("versionId")
			if selected != versionID {
				t.Error("HEAD selected the wrong object version", selected)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			current := etag
			if changed.Load() {
				if selected == "" {
					current = `"replacement"`
				} else if tc.purge {
					w.WriteHeader(http.StatusNotFound)
					return
				}
			}
			if selected != "" {
				w.Header().Set("X-Amz-Version-Id", selected)
			}
			w.Header().Set("ETag", current)
			w.Header().Set("Content-Length", strconv.Itoa(len(resumeTestObject)))
		case r.Method == http.MethodGet && r.URL.Path == "/object":
			number, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
			if err != nil || number < 1 || number > len(parts) || r.URL.Query().Get("versionId") != versionID ||
				(versionID == "" && r.Header.Get("If-Match") != etag) || (versionID != "" && r.Header.Get("If-Match") != "") {
				t.Error("data request did not pin an expected part")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			i := number - 1
			if reads[i].Add(1) == 1 && number == len(parts) {
				close(interrupted)
				<-r.Context().Done()
				return
			}
			start, end := offsets[i], offsets[i+1]
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(resumeTestObject)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start))
			w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(len(parts)))
			if tc.versioned {
				w.Header().Set("X-Amz-Version-Id", versionID)
			} else {
				w.Header().Set("X-Amz-Checksum-Sha256", parts[i].Value)
			}
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, resumeTestObject[start:end])
		case r.Method == http.MethodPost && r.URL.Path == apiPath+"/signed-url":
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != "key" || request.VersionID != versionID {
				t.Error("invalid signing request", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			signed := api.ObjectSignedRequest{Method: request.Method, URL: server.URL + "/object?capability=private", ExpiresAt: time.Now().Add(time.Minute)}
			if tc.versioned {
				signed.URL += "&versionId=" + versionID
			}
			pinned := (tc.versioned && request.IfMatch == "") || (!tc.versioned && request.IfMatch == etag)
			switch {
			case !tc.planned && request.Method == http.MethodHead && request.IfMatch == "":
			case !tc.planned && request.VerifyMultipart && pinned && request.ChecksumMode == "ENABLED":
				manifestRequests.Add(1)
				signed.MultipartChecksum = &manifest
			case request.ValidSignedPartRead() && pinned && *request.PartNumber <= int32(len(parts)):
				number := *request.PartNumber
				if tc.planned {
					planNumber := planRequests.Load()
					proof := r.Header.Get(api.ObjectDownloadPartProofHeader)
					needsFailover := tc.expireFirstProof && planNumber == 2 && number == 1
					if needsFailover && proof == "" {
						failoverSignatures.Add(1)
					} else if proof != fmt.Sprintf("fixture-plan-%d-part-%d", planNumber, number) {
						t.Error("part signing omitted the matching plan proof")
						w.WriteHeader(http.StatusBadRequest)
						return
					} else if needsFailover {
						api.WriteProblem(w, &api.Problem{Status: http.StatusNotImplemented, Code: "object_download_plan_unavailable"})
						return
					}
					if tc.expireFirstProof && planNumber == 2 && number == 2 && quotaReached.CompareAndSwap(false, true) {
						api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict", LimitKind: "active_url_capabilities"})
						return
					}
					if tc.expireFirstProof && planNumber == 1 {
						api.WriteProblem(w, &api.Problem{Status: http.StatusPreconditionFailed, Code: api.ObjectDownloadPlanExpiredCode})
						return
					}
				}
				signs[number-1].Add(1)
				signed.URL += "&partNumber=" + strconv.Itoa(int(number))
				if !tc.versioned {
					signed.Headers = map[string]string{"If-Match": etag, "X-Amz-Checksum-Mode": "ENABLED"}
				}
			default:
				t.Error("unexpected signing request", request)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(signed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	destination := filepath.Join(dir, "destination")
	if tc.force {
		if err := os.WriteFile(destination, []byte("previous"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "resume-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := func(workers string) *exec.Cmd {
		args := []string{"-test.run=^TestBucketDownloadResumeProcess$", "--", "bucket", "download",
			"demo", bucket, "key", destination, "--parallel", workers, "--resume"}
		if tc.force {
			args = append(args, "--force")
		}
		if tc.versioned {
			args = append(args, "--version-id", versionID)
		}
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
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
	var waitErr error
	go func() {
		waitErr = first.Wait()
		close(stopped)
	}()
	defer func() {
		_ = first.Process.Kill()
		<-stopped
	}()
	select {
	case <-interrupted:
	case <-stopped:
		t.Fatalf("first CLI exited before its third part: %v\n%s", waitErr, output.String())
	case <-ctx.Done():
		t.Fatal("first CLI never requested its third part")
	}

	concurrent := command("2")
	concurrent.Env = append(concurrent.Env, "XDG_STATE_HOME="+t.TempDir())
	if output, err := concurrent.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("locked by another Gregale process")) {
		t.Fatalf("second CLI did not reject the concurrent download: %v\n%s", err, output)
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if waitErr == nil {
		t.Fatal("expected the first CLI to be killed")
	}
	if content, err := os.ReadFile(destination); (tc.force && (err != nil || string(content) != "previous")) || (!tc.force && !os.IsNotExist(err)) {
		t.Fatal("interruption changed the destination", string(content), err)
	}

	states, err := filepath.Glob(filepath.Join(dir, ".gregale-download-*"))
	if err != nil || len(states) != 1 {
		t.Fatal("interrupted download did not keep one checkpoint", states, err)
	}
	saved, err := os.ReadFile(filepath.Join(states[0], downloadCheckpointRecord))
	if err != nil || bytes.Contains(saved, []byte("capability=private")) || bytes.Contains(saved, []byte("resume-fixture-token")) || bytes.Contains(saved, []byte("fixture-plan-")) {
		t.Fatal("checkpoint could not be read or contains a credential", err)
	}
	var checkpoint bucketDownloadCheckpoint
	if err := json.Unmarshal(saved, &checkpoint); err != nil || checkpoint.Identity.VersionID != versionID {
		t.Fatal("checkpoint saved the wrong version", checkpoint.Identity.VersionID, err)
	}
	markers, err := os.ReadFile(filepath.Join(states[0], downloadCheckpointProgress))
	if err != nil || !bytes.Equal(markers, []byte{1, 1}) {
		t.Fatal("unexpected durable parts at interruption", markers, err)
	}
	if tc.damage {
		file, err := os.OpenFile(filepath.Join(states[0], downloadCheckpointData), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteAt([]byte("x"), int64(offsets[1])); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}

	changed.Store(tc.replace)
	result, runErr := command("2").CombinedOutput()
	content, readErr := os.ReadFile(destination)
	if tc.purge || tc.replace && !tc.versioned {
		message := "object changed since the download was saved"
		if tc.purge {
			message = "the selected object version is unavailable"
		}
		if runErr == nil || !bytes.Contains(result, []byte(message)) ||
			readErr != nil || string(content) != "previous" || manifestRequests.Load() != 1 {
			t.Fatalf("resume did not stop on the changed object: %v %v %q\n%s", runErr, readErr, content, result)
		}
		after, err := os.ReadFile(filepath.Join(states[0], downloadCheckpointRecord))
		if err != nil || !bytes.Equal(saved, after) {
			t.Fatal("resume changed the original checkpoint", err)
		}
	} else {
		if runErr != nil || !bytes.Contains(result, []byte("completed")) || readErr != nil || string(content) != resumeTestObject {
			t.Fatalf("resume did not publish the verified object: %v %v %q\n%s", runErr, readErr, content, result)
		}
		if tc.versioned && !bytes.Contains(result, []byte("Version: "+versionID)) {
			t.Fatalf("download result omitted the selected version: %s", result)
		}
		if _, err := os.Stat(states[0]); !os.IsNotExist(err) {
			t.Fatal("completed download left its checkpoint behind", err)
		}
	}
	if tc.planned {
		wantPlans := int32(2)
		if tc.expireFirstProof {
			wantPlans++
			if !quotaReached.Load() {
				t.Fatal("expected the planned download to retry a temporarily full URL quota")
			}
			if got := failoverSignatures.Load(); got != 1 {
				t.Fatal("expected one legacy signature on a different API host", got)
			}
		}
		if planRequests.Load() != wantPlans {
			t.Fatal("unexpected number of plan requests", planRequests.Load(), wantPlans)
		}
	}
	for i, n := range tc.want {
		if read, sign := reads[i].Load(), signs[i].Load(); read != n || sign != n {
			t.Fatalf("part %d signed %d and fetched %d times, expected %d", i+1, sign, read, n)
		}
	}
}

func TestBucketDownloadResumeProcess(t *testing.T) {
	if os.Getenv("GREGALE_TEST_DOWNLOAD_RESUME") != "1" {
		return
	}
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

func TestBucketDownloadResumeFlags(t *testing.T) {
	args := []string{"download", "demo", uuid.NewString(), "key", "file", "--resume"}
	if _, err := parseBucketTransfer(args); err == nil || !strings.Contains(err.Error(), "--resume requires --parallel") {
		t.Fatal("resume should require parallel downloads", err)
	}
	if opts, err := parseBucketTransfer(append(args, "--parallel", "2")); err != nil || !opts.resumeDownload {
		t.Fatal("could not enable download resume", err)
	}
}
