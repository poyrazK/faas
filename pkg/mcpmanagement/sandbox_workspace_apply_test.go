package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const testWorkspaceRestartID = "5f4608ba-7494-4591-b561-41775807cdf6"

func serveWorkspaceApply(w http.ResponseWriter, r *http.Request) {
	var req api.SandboxWorkspaceApplyRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "invalid body", 400)
		return
	}
	if len(req.Changes) == 1 && req.Validate() == nil && req.Changes[0].Operation == "create" && *req.Changes[0].Content == "" {
		item := api.SandboxWorkspaceApplyItem{State: "applied", Operation: "create", SandboxFileEditResult: api.SandboxFileEditResult{Applied: true, Path: req.Changes[0].Path, AfterSHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}
		_ = json.NewEncoder(w).Encode(api.SandboxWorkspaceApplyResult{State: item.State, Items: []api.SandboxWorkspaceApplyItem{item}})
		return
	}
	if len(req.Edits) != 1 || req.Edits[0].Path != "config" || req.Edits[0].NewText == nil || *req.Edits[0].NewText != "" {
		http.Error(w, "unexpected edit", 400)
		return
	}
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{Path: "config", Matches: 1, BeforeSHA256: strings.Repeat("a", 64), AfterSHA256: strings.Repeat("b", 64), BeforeBytes: 3, Applied: true}}
	if req.DryRun {
		item.State, item.Applied, item.Patch = "preview", false, "-old\n"
	} else if req.Plan != nil {
		if req.Plan.PlanID != testEditPlanID || req.Edits[0].ExpectedSHA256 != "" || !req.Plan.RequireUndo {
			http.Error(w, "incorrect plan", 400)
			return
		}
		req.RequireUndo = req.Plan.RequireUndo
	} else if req.IdempotencyKey != "retry-1" || req.Edits[0].ExpectedSHA256 != item.BeforeSHA256 {
		http.Error(w, "missing key or digest", 400)
		return
	}
	out := api.SandboxWorkspaceApplyResult{State: item.State, Items: []api.SandboxWorkspaceApplyItem{item}}
	if (req.RequireUndo || req.RollbackOnFailure) && !req.DryRun {
		out.BaselineID, out.UndoID = testWorkspaceBaselineID, "8edbf6c9-8169-4108-a144-bca17843fd18"
		out.ServiceRestarts = []api.SandboxEditRestartNotice{{Name: "api", State: "scheduled", RestartID: testWorkspaceRestartID}}
		if req.WaitServicesMillis == 250 {
			out.ServiceVerification = &api.SandboxServiceVerification{Outcome: "timeout", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: testWorkspaceRestartID, State: "scheduled"}}}
			if req.RollbackOnFailure {
				out.ServiceRollback = &api.SandboxServiceRollback{State: "skipped", Reason: "wait_timeout"}
			}
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func serveWorkspaceUndo(w http.ResponseWriter, r *http.Request) {
	var req api.SandboxWorkspaceUndoRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Validate() != nil || req.Receipt.BaselineID != testWorkspaceBaselineID || (!req.DryRun && req.IdempotencyKey != "undo-1") {
		http.Error(w, "unexpected undo", 400)
		return
	}
	if len(req.Receipt.ServiceRestarts) != 1 || req.Receipt.ServiceRestarts[0].State != "scheduled" {
		http.Error(w, "incomplete receipt", 400)
		return
	}
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: req.Receipt.Items[0].Reverse()}
	item.Applied = true
	if req.DryRun {
		item.State, item.Applied, item.Patch = "preview", false, "+old\n"
	}
	out := api.SandboxWorkspaceApplyResult{State: item.State, Items: []api.SandboxWorkspaceApplyItem{item}}
	if !req.DryRun {
		out.ServiceRestarts = []api.SandboxEditRestartNotice{{Name: "api", State: "coalesced", RestartID: testWorkspaceRestartID}}
		if req.WaitServicesMillis == 4000 && req.Receipt.ServiceVerification != nil && req.Receipt.ServiceVerification.Outcome == "timeout" {
			out.ServiceVerification = &api.SandboxServiceVerification{Outcome: "ready", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: testWorkspaceRestartID, State: "running", Replacement: "c0123456789abcdef"}}}
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func TestSandboxWorkspaceChangesTool(t *testing.T) {
	f := newSandboxAPI()
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	c := map[string]any{"operation": "create", "path": "src/empty"}
	args := map[string]any{"sandbox_id": "sbx-ready", "changes": []any{c}}
	callTool(t, ctx, rw, applyWorkspaceTool, args, true)
	if len(f.reads) != 0 {
		t.Fatal("missing content reached session lookup")
	}
	c["content"] = ""
	out := callTool(t, ctx, rw, applyWorkspaceTool, args, false)
	if stringField(t, out, "state") != "applied" || !strings.Contains(string(out["items"]), "src/empty") || len(f.dataAuth) != 1 {
		t.Fatal(out)
	}
}

func TestSandboxWorkspaceRollbackTool(t *testing.T) {
	f := newSandboxAPI()
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	edit := map[string]any{"path": "config", "old_text": "old", "new_text": "", "expected_sha256": strings.Repeat("a", 64)}
	args := map[string]any{"sandbox_id": "sbx-ready", "edits": []any{edit}, "idempotency_key": "retry-1", "rollback_on_failure": true}
	callTool(t, ctx, rw, applyWorkspaceTool, args, true)
	if len(f.reads) != 0 {
		t.Fatal("missing wait reached session lookup")
	}
	args["wait_services_ms"] = 250
	got := callTool(t, ctx, rw, applyWorkspaceTool, args, false)
	if !strings.Contains(string(got["service_rollback"]), "wait_timeout") || len(f.dataAuth) != 1 {
		t.Fatal(got)
	}
}

func TestSandboxWorkspaceUndoTool(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, rctx, ro)[undoWorkspaceTool] {
		t.Fatal("undo available with read-only access")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	if !listedTools(t, ctx, rw)[undoWorkspaceTool] {
		t.Fatal("undo missing from the sandbox toolset")
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "receipt": map[string]any{"state": "preview", "items": []any{}}, "dry_run": true}
	callTool(t, ctx, rw, undoWorkspaceTool, args, true)
	if len(f.reads) != 0 {
		t.Fatal("invalid receipt reached session")
	}
	edit := map[string]any{"path": "config", "old_text": "old", "new_text": "", "expected_sha256": strings.Repeat("a", 64)}
	receipt := callTool(t, ctx, rw, applyWorkspaceTool, map[string]any{"sandbox_id": "sbx-ready", "edits": []any{edit}, "idempotency_key": "retry-1", "require_undo": true, "wait_services_ms": 250}, false)
	if !strings.Contains(string(receipt["service_verification"]), "timeout") {
		t.Fatal(receipt)
	}
	args["receipt"] = receipt
	if got := callTool(t, ctx, rw, undoWorkspaceTool, args, false); stringField(t, got, "state") != "preview" || !strings.Contains(string(got["items"]), "+old") {
		t.Fatal(got)
	}
	args["dry_run"], args["idempotency_key"] = false, "undo-1"
	args["wait_services_ms"] = 60001
	callTool(t, ctx, rw, undoWorkspaceTool, args, true)
	args["wait_services_ms"] = 4000
	if got := callTool(t, ctx, rw, undoWorkspaceTool, args, false); stringField(t, got, "state") != "applied" || strings.Contains(string(got["items"]), "+old") || !strings.Contains(string(got["service_restarts"]), "coalesced") || !strings.Contains(string(got["service_verification"]), "ready") || len(f.dataAuth) != 3 || len(f.execs) != 0 {
		t.Fatal(got)
	}
}

func TestSandboxWorkspaceApplyTool(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, rctx, ro)[applyWorkspaceTool] {
		t.Fatal("apply available with read-only access")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	edit := map[string]any{"path": "config", "old_text": "old", "new_text": ""}
	args := map[string]any{"sandbox_id": "sbx-ready", "edits": []any{edit}}
	callTool(t, ctx, rw, applyWorkspaceTool, args, true)
	if len(f.reads) != 0 {
		t.Fatal("unguarded edit reached session")
	}
	args["dry_run"] = true
	if got := callTool(t, ctx, rw, applyWorkspaceTool, args, false); stringField(t, got, "state") != "preview" || !strings.Contains(string(got["items"]), "-old") {
		t.Fatal(got)
	}
	edit["expected_sha256"] = strings.Repeat("a", 64)
	args["dry_run"], args["idempotency_key"] = false, "retry-1"
	got := callTool(t, ctx, rw, applyWorkspaceTool, args, false)
	if stringField(t, got, "state") != "applied" || strings.Contains(string(got["items"]), "-old") || len(f.dataAuth) != 2 || len(f.execs) != 0 {
		t.Fatal(got)
	}
}
