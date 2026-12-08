package main_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobCLIWaitReconnectsAfterInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sending Ctrl+C to a child process requires POSIX signals")
	}
	const jobID = "ac7fa5de-0681-49c0-85fd-486730c7d817"
	const snapshotID = "87bf4096-62dc-4d21-9f6b-5f73b13b3e30"
	const report = "one test failed\n"
	const archivePath = "/v1/sandbox-snapshots/" + snapshotID + "/archive"
	const jobPath = "/v1/sandbox-jobs/" + jobID

	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "report.txt"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.Create(&archive, source, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	receipt := api.PersistSandboxWorkspaceResponse{
		SnapshotID: snapshotID, Bytes: int64(archive.Len()), Entries: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())),
	}
	link := api.SandboxArchiveLink{
		SnapshotID: snapshotID, Bytes: receipt.Bytes, SHA256: receipt.SHA256,
		URL:       archivePath + "?" + api.SandboxFileLinkTokenParam + "=wait-test-ticket",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	exitCode := 7
	job := api.SandboxJob{ID: jobID, State: api.SandboxJobRunning}
	finished := api.SandboxJob{ID: jobID, State: api.SandboxJobFailed, ExitCode: &exitCode, Archive: &receipt}
	var submissions, downloads atomic.Int32
	var complete atomic.Bool
	waitStarted := make(chan struct{}, 1)
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == archivePath {
			checkSandboxDirectoryAuthorization(t, r, "")
			if r.URL.Query().Get(api.SandboxFileLinkTokenParam) != "wait-test-ticket" {
				t.Error("archive request omitted the download ticket")
			}
			downloads.Add(1)
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(archive.Bytes())
			return
		}
		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			submissions.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodGet && r.URL.Path == jobPath:
			if complete.Load() {
				_ = json.NewEncoder(w).Encode(finished)
			} else {
				_ = json.NewEncoder(w).Encode(job)
			}
		case r.Method == http.MethodGet && r.URL.Path == jobPath+"/logs":
			if complete.Load() {
				_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Done: true, Stdout: []byte(report), StdoutOffset: int64(len(report))})
				return
			}
			select {
			case waitStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
		case r.Method == http.MethodPost && r.URL.Path == archivePath+"-link":
			_ = json.NewEncoder(w).Encode(link)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	start := []string{"--json", "sandbox", "job", "run", "--repo", "acme/api", "--artifact", "test-results", "--detach", "--", "./scripts/test"}
	var accepted api.SandboxJob
	if code := main.Run(start); code != 0 || json.Unmarshal(stdout.Bytes(), &accepted) != nil || accepted.ID != jobID {
		t.Fatalf("detached run exited %d, output %s %s", code, stdout, stderr)
	}
	out := filepath.Join(t.TempDir(), "test-results")
	args := []string{"sandbox", "job", "wait", accepted.ID, "--out", out}
	encodedArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestJobWaitRecoverySignalProcess$")
	cmd.Env = append(os.Environ(), "GREGALE_JOB_WAIT_HELPER=1", "GREGALE_JOB_WAIT_API="+os.Getenv("GREGALE_API_URL"),
		"GREGALE_JOB_WAIT_TOKEN="+os.Getenv("GREGALE_TOKEN"), "GREGALE_JOB_WAIT_ARGS="+string(encodedArgs))
	var childOut, childErr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &childOut, &childErr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-waitStarted:
	case err := <-exited:
		t.Fatalf("wait stopped before following logs: %v, output %s %s", err, &childOut, &childErr)
	case <-ctx.Done():
		t.Fatal("wait did not reach the log endpoint")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := <-exited; !errors.As(err, &exitErr) || exitErr.ExitCode() != 130 {
		t.Fatalf("interrupted wait exited with %v, output %s %s", err, &childOut, &childErr)
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) || downloads.Load() != 0 {
		t.Fatalf("interrupted wait touched the report: %v, %d downloads", err, downloads.Load())
	}

	complete.Store(true)
	stdout.Reset()
	stderr.Reset()
	if code := main.Run(args); code != exitCode || !strings.Contains(stdout.String(), "Saved artifact to "+out) ||
		!strings.Contains(stdout.String(), report) {
		t.Fatalf("reconnected wait exited %d, output %s %s", code, stdout, stderr)
	}
	if data, err := os.ReadFile(filepath.Join(out, "report.txt")); err != nil || string(data) != report {
		t.Fatalf("reconnected report = %q, %v", data, err)
	}
	if submissions.Load() != 1 || downloads.Load() != 1 {
		t.Fatalf("reconnection repeated work: submissions=%d downloads=%d", submissions.Load(), downloads.Load())
	}
}
