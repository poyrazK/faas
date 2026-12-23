package sandboxproto_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspaceUndoProtocol(t *testing.T) {
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{
		Path: "src/a", Applied: true, Matches: 1, BeforeBytes: 3, AfterBytes: 0,
		BeforeSHA256: strings.Repeat("a", 64), AfterSHA256: strings.Repeat("b", 64),
	}}
	valid := func() sandboxproto.Request {
		return sandboxproto.Request{Op: sandboxproto.OpWorkspaceUndo, WorkspaceSession: "sbx-1",
			Undo: &api.SandboxWorkspaceUndoRequest{Receipt: api.SandboxWorkspaceApplyResult{
				State: "applied", BaselineID: uuid.NewString(), UndoID: uuid.NewString(), Replayed: true,
				Items: []api.SandboxWorkspaceApplyItem{item},
			}},
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*sandboxproto.Request){
		func(r *sandboxproto.Request) { r.Undo = nil },
		func(r *sandboxproto.Request) { r.WorkspaceSession = "" },
		func(r *sandboxproto.Request) { r.Op = sandboxproto.OpExecList },
		func(r *sandboxproto.Request) { r.Path = "file" },
		func(r *sandboxproto.Request) { r.Baseline = &api.SandboxWorkspaceBaselineRequest{} },
		func(r *sandboxproto.Request) { r.Undo.DryRun = true; r.Undo.IdempotencyKey = "no" },
		func(r *sandboxproto.Request) { r.Undo.IdempotencyKey = "bad key" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.State = "partial" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.UndoID = "" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.BaselineID = "wrong" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items = nil },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items = append(r.Undo.Receipt.Items, item) },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].Path = "../a" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].Applied = false },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].BeforeSHA256 = "" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].AfterSHA256 = item.BeforeSHA256 },
		func(r *sandboxproto.Request) {
			r.Undo.Receipt.Items[0].BeforeBytes = api.SandboxWorkspaceMaxTextBytes + 1
		},
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].Patch = "text" },
		func(r *sandboxproto.Request) { r.Undo.Receipt.Items[0].State = "preview" },
	} {
		req := valid()
		change(&req)
		if req.Validate() == nil {
			t.Errorf("accepted invalid undo case %d", i)
		}
	}
	// A guarded apply must never silently accept a successful response
	// lacking the metadata needed to undo it.
	empty := ""
	apply := api.SandboxWorkspaceApplyRequest{RequireUndo: true, Edits: []api.SandboxFileEditRequest{{Path: item.Path, OldText: "old", NewText: &empty, ExpectedSHA256: item.BeforeSHA256}}}
	raw, _ := json.Marshal(api.SandboxWorkspaceApplyResult{State: "applied", Items: []api.SandboxWorkspaceApplyItem{item}})
	if _, err := api.DecodeSandboxWorkspaceApply(raw, apply); err == nil {
		t.Fatal("accepted missing undo IDs")
	}
}
