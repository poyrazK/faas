package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketDownloadReleasesPendingBatchOnInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sending SIGTERM to a subprocess requires a POSIX signal implementation")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	bucket := uuid.NewString()
	path := "/v1/apps/demo/buckets/" + bucket + "/download-plan"
	plan := api.ObjectDownloadPlan{
		ETag: `"selected"`, SizeBytes: 2, PartProofs: []string{"first", "second"},
		ExpiresAt: time.Now().Add(time.Minute), BatchRecovery: true,
	}
	var layout []objectchecksum.Part
	for i, value := range []string{"a", "b"} {
		sum := sha256.Sum256([]byte(value))
		digest := base64.StdEncoding.EncodeToString(sum[:])
		part := int32(i + 1)
		plan.Manifest.Parts = append(plan.Manifest.Parts, api.ObjectMultipartDownloadPart{PartNumber: part, SizeBytes: 1, ChecksumSHA256: digest})
		layout = append(layout, objectchecksum.Part{Number: part, Size: 1, Value: digest})
	}
	combined, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, layout)
	if err != nil {
		t.Fatal(err)
	}
	plan.Manifest.ChecksumSHA256 = combined.Value

	signing, released := make(chan string, 1), make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case path:
			_ = json.NewEncoder(w).Encode(plan)
		case path + "/parts":
			var req api.ObjectDownloadPartBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.RecoveryToken) != 43 {
				t.Error("signing attempt did not send a recovery token")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			signing <- req.RecoveryToken
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
		case path + "/parts/release":
			var req api.ObjectDownloadPartBatchReleaseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Header.Get("Authorization") != "Bearer release-fixture-token" {
				t.Error("invalid release request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			released <- req.RecoveryToken
			_ = json.NewEncoder(w).Encode(api.ObjectDownloadPartBatchRelease{})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "release-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	destination := filepath.Join(t.TempDir(), "download")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBucketDownloadResumeProcess$", "--", "bucket",
		"download", "demo", bucket, "key", destination, "--parallel", "2")
	cmd.Env = append(os.Environ(), "GREGALE_TEST_DOWNLOAD_RESUME=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()

	var token string
	select {
	case token = <-signing:
	case err := <-done:
		t.Fatalf("CLI exited before signing: %v", err)
	case <-ctx.Done():
		t.Fatal("CLI never reached signing")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !exit.ProcessState.Exited() {
			t.Fatalf("CLI did not exit gracefully after interruption: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("CLI did not finish after interruption")
	}
	select {
	case got := <-released:
		if got != token {
			t.Fatal("CLI released a different signing attempt")
		}
	default:
		t.Fatal("CLI exited without releasing its batch")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interrupted transfer published a destination: %v", err)
	}
}
