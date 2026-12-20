package sandboxproto_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspaceVerificationContract(t *testing.T) {
	after := "new"
	edit := api.SandboxFileEditRequest{Path: "src/a", OldText: "old", NewText: &after, ExpectedSHA256: strings.Repeat("a", 64)}
	apply := api.SandboxWorkspaceApplyRequest{Edits: []api.SandboxFileEditRequest{edit}, WaitServicesMillis: 30000}
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{Path: edit.Path, Matches: 1, Applied: true, BeforeBytes: 3, AfterBytes: 3, BeforeSHA256: edit.ExpectedSHA256, AfterSHA256: strings.Repeat("b", 64)}}
	id := uuid.NewString()
	out := api.SandboxWorkspaceApplyResult{State: "applied", Items: []api.SandboxWorkspaceApplyItem{item}, BaselineID: uuid.NewString(), UndoID: uuid.NewString(), ServiceRestarts: []api.SandboxEditRestartNotice{{Name: "api", RestartID: id, State: "scheduled"}}}
	undo := api.SandboxWorkspaceUndoRequest{Receipt: out, WaitServicesMillis: 1}
	for _, req := range []sandboxproto.Request{
		{Op: sandboxproto.OpWorkspaceApply, WorkspaceSession: "sbx-1", Apply: &apply},
		{Op: sandboxproto.OpWorkspaceUndo, WorkspaceSession: "sbx-1", Undo: &undo},
	} {
		if err := req.Validate(); err != nil {
			t.Fatal(err)
		}
		apply.DryRun, undo.DryRun = true, true
		if req.Validate() == nil {
			t.Fatal("accepted wait with dry run")
		}
		apply.DryRun, undo.DryRun = false, false
	}
	for _, ms := range []int64{-1, 60001} {
		bad := undo
		bad.WaitServicesMillis = ms
		if bad.Validate() == nil {
			t.Fatal(ms)
		}
	}
	check := func(want bool) {
		t.Helper()
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		_, err = api.DecodeSandboxWorkspaceApply(raw, apply)
		if (err == nil) != want {
			t.Fatalf("accepted=%t %s %v", err == nil, raw, err)
		}
	}
	check(false)
	v := &api.SandboxServiceVerification{Outcome: "timeout", Items: []api.SandboxServiceVerificationItem{{Name: "api", RestartID: id, State: "scheduled"}}}
	out.ServiceVerification = v
	check(true)
	// A verification timeout cannot excuse a skipped file in an applied
	// receipt, even when no retained baseline is involved.
	base, undoID := out.BaselineID, out.UndoID
	out.BaselineID, out.UndoID = "", ""
	out.Items[0] = api.SandboxWorkspaceApplyItem{State: "skipped", SandboxFileEditResult: api.SandboxFileEditResult{Path: edit.Path}}
	check(false)
	out.Items[0] = item
	out.BaselineID, out.UndoID = base, undoID
	apply.WaitServicesMillis = 0
	check(false)
	apply.WaitServicesMillis = 1
	v.Outcome = "ready"
	check(false)
	h := &v.Items[0]
	h.State = "running"
	check(false)
	h.Replacement = "c0123456789abcdef"
	check(true)
	h.Reason = "private"
	check(false)
	h.Reason = ""
	h.RestartID = uuid.NewString()
	check(false)
	h.RestartID = id
	h.Name = "other"
	check(false)
	h.Name = "api"
	v.Items = append(v.Items, *h)
	check(false)
	v.Items = v.Items[:1]
	out.ServiceRestarts[0].State, out.ServiceRestarts[0].Reason = "blocked", "budget_exhausted"
	check(false)
	v.Items[0].State, v.Items[0].Reason, v.Items[0].Replacement = "blocked", "budget_exhausted", ""
	v.Outcome = "failed"
	check(true)
	if out.Success() || (api.SandboxWorkspaceUndoRequest{Receipt: out}).Validate() != nil {
		t.Fatal("failed verification must preserve undo")
	}
	out.ServiceRestarts[0].RestartID, v.Items[0].RestartID = "invalid", "invalid"
	check(false)
}
