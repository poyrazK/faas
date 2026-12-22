package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func serveSandboxRestore(w http.ResponseWriter, r *http.Request) {
	var req api.SandboxWorkspaceRestoreRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.BaselineID != testWorkspaceBaselineID || req.Path != "src/file" || r.URL.RawQuery != "" {
		http.Error(w, "unexpected restore", 400)
		return
	}
	out := api.SandboxWorkspaceRestoreResult{BaselineID: testWorkspaceBaselineID, Action: api.SandboxRestoreReplace, Applied: !req.DryRun}
	out.Path = req.Path
	out.After = &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("a", 64), Mode: 0o644}
	if req.ExpectedMissing {
		out.Action = api.SandboxRestoreRecreate
	} else {
		out.Before = &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("b", 64), Mode: 0o755}
		if !req.DryRun && (req.ExpectedSHA256 != out.Before.SHA256 || req.ExpectedMode == nil || *req.ExpectedMode != out.Before.Mode) {
			api.WriteProblem(w, api.NewProblem(409, api.CodeSandboxFileConflict, "File changed", "preview again"))
			return
		}
	}
	if req.DryRun {
		out.Patch = "-new\n+old\n"
	}
	_ = json.NewEncoder(w).Encode(out)
}

func TestSandboxWorkspaceRestoreTool(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, rctx, ro)[restoreWorkspaceFileTool] {
		t.Fatal("restore listed on read-only connection")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	args := map[string]any{"sandbox_id": "sbx-ready", "baseline_id": testWorkspaceBaselineID, "path": "src/file"}
	callTool(t, ctx, rw, restoreWorkspaceFileTool, args, true)
	if len(f.reads) != 0 || len(f.dataAuth) != 0 {
		t.Fatal("unguarded restore looked up the session")
	}
	args["dry_run"] = true
	preview := callTool(t, ctx, rw, restoreWorkspaceFileTool, args, false)
	var before api.SandboxWorkspaceFile
	if string(preview["applied"]) != "false" || !strings.Contains(string(preview["patch"]), "+old") || json.Unmarshal(preview["before"], &before) != nil {
		t.Fatalf("preview %v", preview)
	}
	args["dry_run"] = false
	args["expected_mode"] = before.Mode
	args["expected_sha256"] = strings.Repeat("c", 64)
	if code := toolErrorCode(t, callTool(t, ctx, rw, restoreWorkspaceFileTool, args, true)); code != api.CodeSandboxFileConflict {
		t.Fatalf("conflict %s", code)
	}
	args["expected_sha256"] = before.SHA256
	result := callTool(t, ctx, rw, restoreWorkspaceFileTool, args, false)
	if string(result["applied"]) != "true" || result["patch"] != nil {
		t.Fatalf("restore %v", result)
	}
	delete(args, "expected_sha256")
	delete(args, "expected_mode")
	args["expected_missing"] = true
	gone := callTool(t, ctx, rw, restoreWorkspaceFileTool, args, false)
	if stringField(t, gone, "action") != api.SandboxRestoreRecreate || len(f.execs) != 0 || len(f.dataAuth) != 4 {
		t.Fatalf("recreate %v", gone)
	}
	if body, _ := json.Marshal([]any{preview, result, gone}); strings.Contains(string(body), testSessionToken) {
		t.Fatal("exposed session token")
	}
}
