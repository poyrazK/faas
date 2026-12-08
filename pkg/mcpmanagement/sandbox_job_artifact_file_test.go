package mcpmanagement

import (
	"bytes"
	"crypto/sha256"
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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/sandboxreport"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobMCPReadsVerifiedArtifactFile(t *testing.T) {
	const jobID = "1d47e9c0-36c4-4db5-88bb-5e3e6501d5fc"
	const afterID = "73f25cc0-e24b-48e4-b396-1590bbda8855"
	const largeJobID = "8baac5c6-fa79-4efc-b276-fdebb14494ac"
	const largeSnapshotID = "c791ee49-9cb1-4c66-8265-69c805483384"
	const largeArchivePath = "/v1/sandbox-snapshots/" + largeSnapshotID + "/archive"
	const expiredSnapshotID = "17f91867-5cea-4145-94f9-5fbfffdd0254"
	const snapshotID = "3c5f493c-3cd5-41a2-b416-1ed64bc0d447"
	const archivePath = "/v1/sandbox-snapshots/" + snapshotID + "/archive"
	const name = "reports/output.txt"
	const ticket = "test-job-artifact-ticket"
	const suffix = " text outside the excerpt"

	prefix := strings.Repeat("<", sandboxJobArtifactExcerptBytes)
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(name)), []byte(prefix+suffix), 0o644); err != nil {
		t.Fatal(err)
	}
	const legacy = "reports/legacy.txt"
	legacyBytes := bytes.Repeat([]byte{0xff, 'x'}, 5000)
	if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(legacy)), legacyBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	const reportPath = "reports/junit.xml"
	for path, data := range map[string]string{
		reportPath:           `<testsuite name="unit" tests="99"><testcase name="works"/><testcase classname="example" name="broken"><failure message="hidden failure detail"/></testcase><testcase name="crashed"><error>hidden error detail</error></testcase><testcase name="later"><skipped/></testcase></testsuite>`,
		"reports/broken.xml": "<testsuite>",
		"reports/large.xml":  strings.Repeat(" ", api.CIJUnitMaxBytes+1),
	} {
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(path)), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var packed bytes.Buffer
	if err := workspacearchive.Create(&packed, source, 2<<20, 10); err != nil {
		t.Fatal(err)
	}
	archive := packed.Bytes()
	corrupted := bytes.Clone(archive)
	corrupted[4] ^= 1 // The gzip timestamp is outside the uncompressed CRC.
	receipt := api.PersistSandboxWorkspaceResponse{
		SnapshotID: snapshotID, Bytes: int64(len(archive)), Entries: 6, SHA256: fmt.Sprintf("%x", sha256.Sum256(archive)),
	}
	link := api.SandboxArchiveLink{
		SnapshotID: snapshotID, Bytes: receipt.Bytes, SHA256: receipt.SHA256,
		URL: archivePath + "?" + api.SandboxFileLinkTokenParam + "=" + ticket,
	}
	largeReceipt := receipt
	largeReceipt.SnapshotID = largeSnapshotID
	largeReceipt.Bytes = 2 << 30
	largeLink := api.SandboxArchiveLink{
		SnapshotID: largeSnapshotID, Bytes: largeReceipt.Bytes, SHA256: largeReceipt.SHA256,
		URL: largeArchivePath + "?" + api.SandboxFileLinkTokenParam + "=" + ticket,
	}
	exitCode := 7
	var corrupt atomic.Bool
	var requests atomic.Int32
	var largeLinkRequests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodGet && r.URL.Path == archivePath {
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get(api.SandboxFileLinkTokenParam) != ticket {
				t.Error("archive GET must use only the signed ticket")
			}
			body := archive
			if corrupt.Load() {
				body = corrupted
			}
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("sandbox artifact lookup lost the account credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+jobID:
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: jobID, State: api.SandboxJobFailed, ExitCode: &exitCode, Archive: &receipt})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+afterID:
			expired := receipt
			expired.SnapshotID = expiredSnapshotID
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: afterID, State: api.SandboxJobSucceeded, TemplateBuildID: "build-after", Archive: &expired})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+largeJobID:
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: largeJobID, State: api.SandboxJobSucceeded, Archive: &largeReceipt})
		case r.Method == http.MethodPost && r.URL.Path == largeArchivePath+"-link":
			largeLinkRequests.Add(1)
			_ = json.NewEncoder(w).Encode(largeLink)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-snapshots/"+expiredSnapshotID+"/archive-link":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxSnapshotNotFound, "Snapshot not found", "the snapshot has expired"))
		case r.Method == http.MethodPost && r.URL.Path == archivePath+"-link":
			_ = json.NewEncoder(w).Encode(link)
		default:
			t.Errorf("unexpected sandbox artifact request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		AllowWrites: true, Toolsets: []string{ToolsetSandbox}, APIBase: backend.URL, Token: testToken,
	}, api.MCPProtocolVersion)
	for _, rejected := range []string{"../output.txt", "/reports/output.txt", "reports\\output.txt"} {
		out := callTool(t, ctx, cs, readSandboxJobArtifactFileTool, map[string]any{"job_id": jobID, "path": rejected}, true)
		if toolCode(t, out) != "invalid_argument" || requests.Load() != 0 {
			t.Fatalf("invalid path %q contacted the backend or returned %v", rejected, out)
		}
	}
	args := map[string]any{"job_id": jobID, "path": name}
	out := callTool(t, ctx, cs, readSandboxJobArtifactFileTool, args, false)
	if stringField(t, out, "job_id") != jobID || stringField(t, out, "path") != name ||
		stringField(t, out, "content") != prefix || string(out["size_bytes"]) != strconv.Itoa(len(prefix)+len(suffix)) ||
		string(out["truncated"]) != "true" || out["url"] != nil {
		t.Fatalf("unexpected bounded artifact result: %.240s", out)
	}
	normalized := callTool(t, ctx, cs, readSandboxJobArtifactFileTool, map[string]any{"job_id": jobID, "path": legacy}, false)
	if len(stringField(t, normalized, "content")) > sandboxJobArtifactExcerptBytes ||
		string(normalized["size_bytes"]) != strconv.Itoa(len(legacyBytes)) || string(normalized["truncated"]) != "true" {
		t.Fatal("UTF-8 replacement expanded or misreported the excerpt")
	}
	if missing := callTool(t, ctx, cs, readSandboxJobArtifactFileTool, map[string]any{"job_id": jobID, "path": "reports"}, true); toolCode(t, missing) != "sandbox_job_artifact_file_not_found" {
		t.Fatalf("directory read returned %v", missing)
	}
	summaryArgs := map[string]any{"job_id": jobID, "path": reportPath}
	result := callTool(t, ctx, cs, summarizeSandboxJobReportTool, summaryArgs, false)
	var counts ci.TestCounts
	var failures []sandboxreport.JUnitFailure
	if stringField(t, result, "job_id") != jobID || stringField(t, result, "path") != reportPath ||
		stringField(t, result, "job_state") != api.SandboxJobFailed || string(result["exit_code"]) != "7" ||
		json.Unmarshal(result["counts"], &counts) != nil || counts != (ci.TestCounts{Tests: 4, Passed: 1, Failed: 1, Errors: 1, Skipped: 1}) ||
		json.Unmarshal(result["failures"], &failures) != nil || len(failures) != 2 ||
		failures[0] != (sandboxreport.JUnitFailure{Suite: "unit", Class: "example", Name: "broken", Kind: "failure"}) || failures[1].Kind != "error" ||
		bytes.Contains(result["failures"], []byte("hidden")) || result["url"] != nil {
		t.Fatalf("unexpected report summary: %v", result)
	}
	for path, code := range map[string]string{
		"reports/missing.xml": "sandbox_job_report_not_found",
		"reports/broken.xml":  "sandbox_job_report_invalid",
		"reports/large.xml":   "sandbox_job_report_limit_exceeded",
	} {
		out := callTool(t, ctx, cs, summarizeSandboxJobReportTool, map[string]any{"job_id": jobID, "path": path}, true)
		if toolCode(t, out) != code || out["counts"] != nil {
			t.Fatalf("report at %q returned %v, want %s", path, out, code)
		}
	}
	compareArgs := map[string]any{"before_job_id": jobID, "after_job_id": afterID, "path": reportPath}
	compared := callTool(t, ctx, cs, compareSandboxJobsTool, compareArgs, false)
	var junit sandboxreport.JUnitComparison
	if json.Unmarshal(compared["junit"], &junit) != nil || junit.Before.Counts == nil || *junit.Before.Counts != counts ||
		junit.After.Status != "unavailable" || junit.After.Code != api.CodeSandboxSnapshotNotFound || junit.Delta != nil ||
		string(compared["setup_changes"]) != `["template"]` || compared["url"] != nil {
		t.Fatalf("comparison with expired report returned %v", compared)
	}
	delete(compareArgs, "path")
	receiptOnly := callTool(t, ctx, cs, compareSandboxJobsTool, compareArgs, false)
	if receiptOnly["junit"] != nil || receiptOnly["before"] == nil || receiptOnly["after"] == nil {
		t.Fatalf("receipt-only comparison returned %v", receiptOnly)
	}

	for _, tool := range []string{readSandboxJobArtifactFileTool, listSandboxJobArtifactFilesTool, summarizeSandboxJobReportTool} {
		args := map[string]any{"job_id": largeJobID}
		if tool != listSandboxJobArtifactFilesTool {
			args["path"] = reportPath
		}
		result := callTool(t, ctx, cs, tool, args, true)
		if toolCode(t, result) != api.CodeSandboxArtifactInspectionTooLarge ||
			!strings.Contains(stringField(t, result, "hint"), "gregale_get_sandbox_job_artifact") || result["url"] != nil {
			t.Fatalf("large artifact inspection via %s returned %v", tool, result)
		}
	}
	mixed := callTool(t, ctx, cs, compareSandboxJobsTool, map[string]any{
		"before_job_id": largeJobID, "after_job_id": jobID, "path": reportPath,
	}, false)
	var mixedJUnit sandboxreport.JUnitComparison
	if json.Unmarshal(mixed["junit"], &mixedJUnit) != nil || mixedJUnit.After.Counts == nil || *mixedJUnit.After.Counts != counts ||
		mixedJUnit.Before.Status != "limit_exceeded" || mixedJUnit.Before.Code != api.CodeSandboxArtifactInspectionTooLarge ||
		!strings.Contains(mixedJUnit.Before.Hint, "gregale_get_sandbox_job_artifact") || mixedJUnit.Delta != nil {
		t.Fatalf("comparison with a large archive returned %v", mixed)
	}
	if largeLinkRequests.Load() != 0 {
		t.Fatal("inspection requested a link for an archive that cannot fit its budget")
	}
	download := callTool(t, ctx, cs, "gregale_get_sandbox_job_artifact", map[string]any{"job_id": largeJobID}, false)
	if largeLinkRequests.Load() != 1 || stringField(t, download, "url") != backend.URL+largeLink.URL ||
		stringField(t, download, "sha256") != largeReceipt.SHA256 {
		t.Fatalf("archive download fallback returned %v", download)
	}

	corrupt.Store(true)
	for _, path := range []string{reportPath, "reports/missing.xml"} {
		out := callTool(t, ctx, cs, summarizeSandboxJobReportTool, map[string]any{"job_id": jobID, "path": path}, true)
		if toolCode(t, out) != "sandbox_job_archive_invalid" || out["counts"] != nil {
			t.Fatalf("invalid archive disclosed information about %q: %v", path, out)
		}
	}
	badList := callTool(t, ctx, cs, listSandboxJobArtifactFilesTool, map[string]any{"job_id": jobID}, true)
	if toolCode(t, badList) != "sandbox_job_archive_invalid" || badList["files"] != nil {
		t.Fatalf("invalid archive disclosed file metadata: %v", badList)
	}
	failed := callTool(t, ctx, cs, readSandboxJobArtifactFileTool, args, true)
	if toolCode(t, failed) != "sandbox_job_archive_invalid" || failed["content"] != nil || failed["url"] != nil {
		t.Fatalf("invalid archive disclosed report content or link: %v", failed)
	}
}
