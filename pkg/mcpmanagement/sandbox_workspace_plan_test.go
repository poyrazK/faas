package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const testEditPlanID = "68f0030d-f34c-444d-882d-5fee77780a24"

func serveWorkspacePlan(w http.ResponseWriter, r *http.Request) {
	var req api.SandboxWorkspacePlanRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || !req.RequireUndo || req.Validate() != nil || len(req.Edits) != 1 || req.Edits[0].Path != "config" {
		http.Error(w, "invalid plan request", 400)
		return
	}
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
	item := api.SandboxWorkspaceApplyItem{State: "preview", Patch: "-old\n", SandboxFileEditResult: api.SandboxFileEditResult{Path: "config", Matches: 1, BeforeBytes: 3, BeforeSHA256: before, AfterSHA256: after}}
	p := &api.SandboxWorkspacePlan{
		PlanID: testEditPlanID, SandboxID: "sbx-ready", ExpiresAt: "2030-01-01T00:00:00Z", EditsSHA256: api.SandboxWorkspaceEditsSHA256(req.Edits), RequireUndo: true, BaselineID: testWorkspaceBaselineID,
		Files: []api.SandboxWorkspacePlanFile{{BeforeSHA256: before, AfterSHA256: after}},
	}
	_ = json.NewEncoder(w).Encode(api.SandboxWorkspacePlanResult{SandboxWorkspaceApplyResult: api.SandboxWorkspaceApplyResult{State: "preview", Items: []api.SandboxWorkspaceApplyItem{item}}, Plan: p})
}

func TestSandboxWorkspacePlanTool(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, rctx, ro)[planWorkspaceTool] {
		t.Fatal("plan exposed with writes disabled")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	if !listedTools(t, ctx, rw)[planWorkspaceTool] {
		t.Fatal("missing sandbox plan tool")
	}
	edit := map[string]any{"path": "config", "old_text": "old", "new_text": ""}
	args := map[string]any{"sandbox_id": "sbx-ready", "edits": []any{edit}, "require_undo": true}
	out := callTool(t, ctx, rw, planWorkspaceTool, args, false)
	if stringField(t, out, "state") != "preview" || !strings.Contains(string(out["items"]), "-old") || !strings.Contains(string(out["plan"]), testEditPlanID) {
		t.Fatal(out)
	}
	delete(args, "require_undo")
	args["plan"] = out["plan"]
	edit["old_text"] = "other"
	callTool(t, ctx, rw, applyWorkspaceTool, args, true)
	if len(f.dataAuth) != 1 {
		t.Fatal("changed edits reached the sandbox")
	}
	edit["old_text"] = "old"
	receipt := callTool(t, ctx, rw, applyWorkspaceTool, args, false)
	if stringField(t, receipt, "state") != "applied" || stringField(t, receipt, "baseline_id") != testWorkspaceBaselineID {
		t.Fatal(receipt)
	}
	undo := callTool(t, ctx, rw, undoWorkspaceTool, map[string]any{"sandbox_id": "sbx-ready", "dry_run": true, "receipt": receipt}, false)
	if stringField(t, undo, "state") != "preview" || len(f.dataAuth) != 3 || len(f.execs) != 0 {
		t.Fatal(undo)
	}
}
