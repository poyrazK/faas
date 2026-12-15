package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/sandboxreport"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobCLIDownloadsFailedJobArtifact(t *testing.T) {
	const jobID = "8c7f3c21-e6a9-48e4-a8aa-e3858d7b661a"
	const afterID = "1414d095-3f0c-468c-99c6-a8f1d59ce892"
	const sourceID = "ab1c6767-dab2-487b-95ee-c84518ecec92"
	const snapshotID = "e42df551-3697-45a8-9a5b-997ea04b549a"
	const report = `<testsuite name="unit" tests="99"><testcase name="works"/><testcase classname="example" name="broken"><failure message="hidden failure detail"/></testcase><testcase name="crashed"><error>hidden error detail</error></testcase><testcase name="later"><skipped/></testcase></testsuite>`
	jobPath := "/v1/sandbox-jobs/" + jobID
	archivePath := "/v1/sandbox-snapshots/" + snapshotID
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "nested", "report.txt"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	const coverage = "coverage report\n"
	if err := os.WriteFile(filepath.Join(source, "nested", "coverage.txt"), []byte(coverage), 0o644); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	if err := workspacearchive.Create(&packed, source, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	archive := packed.Bytes()
	corrupted := bytes.Clone(archive)
	corrupted[4] ^= 1 // Change the gzip timestamp without changing the decompressed content.
	receipt := api.PersistSandboxWorkspaceResponse{
		SnapshotID: snapshotID, Bytes: int64(len(archive)), Entries: 3,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(archive)),
	}
	link := api.SandboxArchiveLink{
		SnapshotID: snapshotID, Bytes: receipt.Bytes, SHA256: receipt.SHA256,
		URL:       archivePath + "/archive?" + api.SandboxFileLinkTokenParam + "=job-artifact-ticket",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	exitCode := 7
	job := api.SandboxJob{ID: jobID, State: api.SandboxJobFailed, ExitCode: &exitCode, Archive: &receipt}
	job.Template = "test"
	job.TemplateBuildID = "build-1"
	afterJob := job
	afterJob.ID, afterJob.TemplateBuildID, afterJob.State = afterID, "build-2", api.SandboxJobSucceeded
	success := 0
	afterJob.ExitCode = &success
	var downloads atomic.Int32
	var recovered atomic.Bool
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == archivePath+"/archive" {
			checkSandboxDirectoryAuthorization(t, r, "")
			if r.URL.Query().Get(api.SandboxFileLinkTokenParam) != "job-artifact-ticket" {
				t.Error("archive request omitted the download ticket")
			}
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
			body := archive
			switch downloads.Add(1) {
			case 2:
				body = archive[:len(archive)-8]
			case 3, 7:
				body = corrupted
			}
			_, _ = w.Write(body)
			return
		}

		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-snapshots/source/lookup":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-snapshots/source":
			size, err := io.Copy(io.Discard, r.Body)
			if err != nil || size == 0 {
				t.Errorf("source upload size = %d, %v", size, err)
			}
			snapshot := api.SandboxSnapshot{ID: sourceID, State: "ready", Bytes: size, SHA256: r.Header.Get(api.SandboxSourceSHA256Header)}
			_ = json.NewEncoder(w).Encode(snapshot)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			var req api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Artifact != "test-results" || req.SnapshotID != sourceID {
				t.Errorf("job request = %+v, %v", req, err)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodGet && r.URL.Path == jobPath+"/logs":
			_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Done: true})
		case r.Method == http.MethodGet && r.URL.Path == jobPath:
			result := job
			if recovered.Load() {
				recoveredArchive := receipt
				recoveredArchive.Entries = 0
				recoveredArchive.EntriesUnknown = true
				result.Archive = &recoveredArchive
			}
			_ = json.NewEncoder(w).Encode(result)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+afterID:
			_ = json.NewEncoder(w).Encode(afterJob)
		case r.Method == http.MethodPost && r.URL.Path == archivePath+"/archive-link":
			_ = json.NewEncoder(w).Encode(link)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	out := filepath.Join(t.TempDir(), "test-results")
	args := []string{"sandbox", "job", "run", "--source", source, "--artifact", "test-results", "--out", out, "--", "./scripts/test"}
	if code := main.Run(args); code != exitCode || !strings.Contains(stdout.String(), "Saved artifact to "+out) {
		t.Fatalf("job run exited %d, output %s %s", code, stdout, stderr)
	}
	if data, err := os.ReadFile(filepath.Join(out, "nested", "report.txt")); err != nil || string(data) != report {
		t.Fatalf("job run report = %q, %v", data, err)
	}

	parent := t.TempDir()
	out = filepath.Join(parent, "test-results")
	args = []string{"sandbox", "job", "artifact", jobID, "--out", out}
	for _, detail := range []string{"unexpected EOF", "expected size and checksum"} {
		stdout.Reset()
		stderr.Reset()
		if code := main.Run(args); code == 0 || !strings.Contains(stderr.String(), detail) {
			t.Fatalf("bad download exited %d, output %s %s", code, stdout, stderr)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("bad download left directory entries %v, %v", entries, err)
		}
	}

	stdout.Reset()
	stderr.Reset()
	var saved struct {
		Path    string `json:"path"`
		Bytes   int64  `json:"bytes"`
		Entries int64  `json:"entries"`
		SHA256  string `json:"sha256"`
	}
	if code := main.Run(append([]string{"--json"}, args...)); code != 0 || json.Unmarshal(stdout.Bytes(), &saved) != nil ||
		saved.Path != out || saved.Bytes != receipt.Bytes || saved.Entries != receipt.Entries || saved.SHA256 != receipt.SHA256 {
		t.Fatalf("download retry exited %d, output %s %s", code, stdout, stderr)
	}
	if data, err := os.ReadFile(filepath.Join(out, "nested", "report.txt")); err != nil || string(data) != report {
		t.Fatalf("retried download report = %q, %v", data, err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "job", "artifact", jobID}); code != 0 ||
		strings.TrimSpace(stdout.String()) != os.Getenv("GREGALE_API_URL")+link.URL || downloads.Load() != 4 {
		t.Fatalf("archive link request exited %d, output %s %s, downloads = %d", code, stdout, stderr, downloads.Load())
	}

	stdout.Reset()
	stderr.Reset()
	var first workspacearchive.FilePage
	args = []string{"--json", "sandbox", "job", "artifact", "--list", "--limit", "1", jobID}
	if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &first) != nil || first.NextOffset != 1 ||
		len(first.Files) != 1 || first.Files[0] != (workspacearchive.FileEntry{Path: "nested/coverage.txt", SizeBytes: int64(len(coverage))}) {
		t.Fatalf("first artifact page exited %d, output %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	var second workspacearchive.FilePage
	if code := main.Run(append(args, "--offset", strconv.Itoa(first.NextOffset))); code != 0 ||
		json.Unmarshal(stdout.Bytes(), &second) != nil || second.NextOffset != 0 || len(second.Files) != 1 ||
		second.Files[0] != (workspacearchive.FileEntry{Path: "nested/report.txt", SizeBytes: int64(len(report))}) {
		t.Fatalf("second artifact page exited %d, output %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "job", "artifact", jobID, "--list"}); code == 0 || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), "expected size and checksum") {
		t.Fatalf("corrupted artifact listing exited %d, output %s %s", code, stdout, stderr)
	}

	stdout.Reset()
	stderr.Reset()
	reportArgs := []string{"sandbox", "job", "report", jobID, "--junit", "nested/report.txt"}
	var summary sandboxreport.JUnitSummary
	if code := main.Run(append([]string{"--json"}, reportArgs...)); code != 0 || json.Unmarshal(stdout.Bytes(), &summary) != nil ||
		summary.JobID != jobID || summary.JobState != api.SandboxJobFailed || summary.ExitCode == nil || *summary.ExitCode != exitCode ||
		summary.Path != "nested/report.txt" || summary.Counts != (ci.TestCounts{Tests: 4, Passed: 1, Failed: 1, Errors: 1, Skipped: 1}) ||
		len(summary.Failures) != 2 || summary.Failures[0] != (sandboxreport.JUnitFailure{Suite: "unit", Class: "example", Name: "broken", Kind: "failure"}) ||
		summary.Failures[1].Kind != "error" || strings.Contains(stdout.String(), "hidden") || strings.Contains(stdout.String(), "job-artifact-ticket") {
		t.Fatalf("JSON report exited %d, output %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	if code := main.Run(reportArgs); code != 0 || !strings.Contains(stdout.String(), "exit 7") ||
		!strings.Contains(stdout.String(), "4 tests, 1 passed, 1 failed, 1 errored, 1 skipped") ||
		!strings.Contains(stdout.String(), `"broken"`) {
		t.Fatalf("text report exited %d, output %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	compareArgs := []string{"sandbox", "job", "compare", jobID, afterID, "--junit", "nested/report.txt"}
	var comparison sandboxreport.JobComparison
	if code := main.Run(append([]string{"--json"}, compareArgs...)); code != 0 ||
		json.Unmarshal(stdout.Bytes(), &comparison) != nil || comparison.Before.JobID != jobID || comparison.After.JobID != afterID ||
		comparison.After.ExitCode == nil || *comparison.After.ExitCode != 0 ||
		strings.Join(comparison.SetupChanges, ",") != "template" || comparison.JUnit == nil ||
		comparison.JUnit.CaseSet != "same" || comparison.JUnit.Delta == nil || *comparison.JUnit.Delta != (ci.TestCounts{}) {
		t.Fatalf("JSON job comparison exited %d, output %s %s", code, stdout, stderr)
	}

	stdout.Reset()
	if code := main.Run(compareArgs); code != 0 || !strings.Contains(stdout.String(), "exit 7") ||
		!strings.Contains(stdout.String(), "exit 0") || !strings.Contains(stdout.String(), "Recorded setup differences  template") ||
		!strings.Contains(stdout.String(), "Test identities  same") {
		t.Fatalf("text job comparison exited %d, output %s %s", code, stdout, stderr)
	}
	t.Run("recovered archive with unknown entry count", func(t *testing.T) {
		recovered.Store(true)
		defer recovered.Store(false)
		for _, asJSON := range []bool{false, true} {
			stdout.Reset()
			stderr.Reset()
			destination := filepath.Join(t.TempDir(), "recovered-results")
			args := []string{"sandbox", "job", "artifact", jobID, "--out", destination}
			if asJSON {
				args = append([]string{"--json"}, args...)
			}
			if code := main.Run(args); code != 0 {
				t.Fatalf("recovered download exited %d, output %s %s", code, stdout, stderr)
			}
			if asJSON {
				var result struct {
					Bytes   int64  `json:"bytes"`
					Entries *int64 `json:"entries"`
				}
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Entries != nil || result.Bytes != receipt.Bytes {
					t.Fatalf("JSON recovered download = %s, %v", stdout, err)
				}
			} else if strings.Contains(stdout.String(), " entries") || !strings.Contains(stdout.String(), fmt.Sprintf("(%d bytes)", receipt.Bytes)) {
				t.Fatalf("text recovered download = %s", stdout)
			}
			if data, err := os.ReadFile(filepath.Join(destination, "nested", "report.txt")); err != nil || string(data) != report {
				t.Fatalf("recovered report = %q, %v", data, err)
			}
		}
	})

	t.Run("missing report", func(t *testing.T) {
		stdout.Reset()
		diagnostics, err := os.CreateTemp(t.TempDir(), "stderr-*.json")
		if err != nil {
			t.Fatal(err)
		}
		defer diagnostics.Close()
		previous := os.Stderr
		os.Stderr = diagnostics
		defer func() { os.Stderr = previous }()
		code := main.Run([]string{"--json", "sandbox", "job", "report", jobID, "--junit", "nested/missing.xml"})
		body, err := os.ReadFile(diagnostics.Name())
		var problem api.Problem
		if code != 4 || stdout.Len() != 0 || err != nil || json.Unmarshal(body, &problem) != nil ||
			problem.Code != "sandbox_job_report_not_found" {
			t.Fatalf("missing report exited %d, output %s %s, read error %v", code, stdout, body, err)
		}
	})
}
