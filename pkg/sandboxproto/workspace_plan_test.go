package sandboxproto_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspacePlanProtocol(t *testing.T) {
	next := "after"
	edits := []api.SandboxFileEditRequest{{Path: "src/a", OldText: "old", NewText: &next}}
	plan := api.SandboxWorkspacePlanRequest{Edits: edits, RequireUndo: true}
	req := sandboxproto.Request{Op: sandboxproto.OpWorkspacePlan, WorkspaceSession: "sbx-1", Plan: &plan}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []sandboxproto.Request{
		{Op: req.Op, Plan: &plan}, {Op: req.Op, WorkspaceSession: "sbx-1"},
		{Op: req.Op, WorkspaceSession: "sbx-1", Plan: &plan, Path: "other"},
		{Op: req.Op, WorkspaceSession: "sbx-1", Plan: &plan, Undo: &api.SandboxWorkspaceUndoRequest{}},
		{Op: sandboxproto.OpExecList, Plan: &plan},
	} {
		if bad.Validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
	makeApply := func() sandboxproto.Request {
		p := &api.SandboxWorkspacePlan{
			PlanID: uuid.NewString(), SandboxID: "sbx-1", ExpiresAt: "2025-01-01T00:00:00Z",
			EditsSHA256: api.SandboxWorkspaceEditsSHA256(edits), RequireUndo: true, BaselineID: uuid.NewString(),
			Files: []api.SandboxWorkspacePlanFile{{BeforeSHA256: before, AfterSHA256: after}},
		}
		return sandboxproto.Request{Op: sandboxproto.OpWorkspaceApply, WorkspaceSession: "sbx-1", Apply: &api.SandboxWorkspaceApplyRequest{Edits: append([]api.SandboxFileEditRequest(nil), edits...), Plan: p}}
	}
	if err := makeApply().Validate(); err != nil {
		t.Fatal(err)
	}
	for i, modify := range []func(*api.SandboxWorkspaceApplyRequest){
		func(a *api.SandboxWorkspaceApplyRequest) { a.DryRun = true },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan = nil },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.SandboxID = "sbx-2" },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.PlanID = "bad" },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.ExpiresAt = "expired" },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.BaselineID = "" },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.RequireUndo = false },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.Files = nil },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.Files[0].BeforeSHA256 = after },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Plan.Files[0].AfterSHA256 = "bad" },
		func(a *api.SandboxWorkspaceApplyRequest) { a.Edits[0].OldText = "other" },
		func(a *api.SandboxWorkspaceApplyRequest) {
			a.Edits[0].ExpectedSHA256 = after
			a.Plan.EditsSHA256 = api.SandboxWorkspaceEditsSHA256(a.Edits)
		},
	} {
		r := makeApply()
		modify(r.Apply)
		if r.Validate() == nil {
			t.Errorf("accepted invalid planned apply %d", i)
		}
	}
	r := makeApply()
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{
		Path: "src/a", Applied: true, BeforeBytes: 3, AfterBytes: 5, Matches: 1, BeforeSHA256: before, AfterSHA256: after,
	}}
	out := api.SandboxWorkspaceApplyResult{State: "applied", Replayed: true, Items: []api.SandboxWorkspaceApplyItem{item}, BaselineID: r.Apply.Plan.BaselineID, UndoID: uuid.NewString()}
	raw, _ := json.Marshal(out)
	if _, err := api.DecodeSandboxWorkspaceApply(raw, *r.Apply); err != nil {
		t.Fatal(err)
	}
	out.BaselineID = uuid.NewString()
	raw, _ = json.Marshal(out)
	if _, err := api.DecodeSandboxWorkspaceApply(raw, *r.Apply); err == nil {
		t.Fatal("accepted swapped baseline")
	}
	out.BaselineID = r.Apply.Plan.BaselineID
	out.Items[0].AfterSHA256 = strings.Repeat("c", 64)
	raw, _ = json.Marshal(out)
	if _, err := api.DecodeSandboxWorkspaceApply(raw, *r.Apply); err == nil {
		t.Fatal("accepted changed result")
	}
}
