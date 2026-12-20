package sandboxproto_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxWorkspaceApplyProtocol(t *testing.T) {
	replace := ""
	edit := api.SandboxFileEditRequest{Path: "src/a", OldText: "old", NewText: &replace, ExpectedSHA256: strings.Repeat("a", 64)}
	batch := api.SandboxWorkspaceApplyRequest{Edits: []api.SandboxFileEditRequest{edit}}
	req := sandboxproto.Request{Op: sandboxproto.OpWorkspaceApply, WorkspaceSession: "sbx-1", Apply: &batch}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []sandboxproto.Request{
		{Op: req.Op, Apply: &batch}, {Op: req.Op, WorkspaceSession: "sbx-1"},
		{Op: req.Op, WorkspaceSession: "sbx-1", Apply: &batch, Path: "elsewhere"},
		{Op: req.Op, WorkspaceSession: "sbx-1", Apply: &batch, Edit: &edit},
		{Op: sandboxproto.OpExecList, Apply: &batch},
	} {
		if bad.Validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, modify := range []func(*api.SandboxWorkspaceApplyRequest){
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits = nil },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0].ExpectedSHA256 = "" },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0].ExpectedSHA256 = "bad" },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0].DryRun = true },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0].NewText = nil },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits[0].Path = "./file" },
		func(r *api.SandboxWorkspaceApplyRequest) { r.IdempotencyKey = "has spaces" },
		func(r *api.SandboxWorkspaceApplyRequest) { r.IdempotencyKey = "key"; r.DryRun = true },
		func(r *api.SandboxWorkspaceApplyRequest) { r.Edits = append(r.Edits, edit) },
		func(r *api.SandboxWorkspaceApplyRequest) {
			for i := range 32 {
				e := edit
				e.Path = fmt.Sprint(i)
				r.Edits = append(r.Edits, e)
			}
		},
		func(r *api.SandboxWorkspaceApplyRequest) {
			for i := range 9 {
				e := edit
				e.Path = fmt.Sprint(i)
				e.OldText = strings.Repeat("x", 65536)
				r.Edits = append(r.Edits, e)
			}
		},
	} {
		candidate := api.SandboxWorkspaceApplyRequest{Edits: []api.SandboxFileEditRequest{edit}}
		modify(&candidate)
		req.Apply = &candidate
		if req.Validate() == nil {
			t.Fatal("accepted invalid batch")
		}
	}
}
