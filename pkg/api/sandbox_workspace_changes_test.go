package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxWorkspaceChangesValidation(t *testing.T) {
	text, empty := "hi", ""
	hash := strings.Repeat("a", 64)
	type change = api.SandboxWorkspaceFileChange
	ops := []change{
		{Operation: "create", Path: "a", Content: &empty},
		{Operation: "edit", Path: "b", OldText: "a", NewText: &text, ExpectedSHA256: hash},
		{Operation: "rename", Path: "c", To: "d", ExpectedSHA256: hash},
		{Operation: "delete", Path: "e", ExpectedSHA256: hash},
	}
	req := api.SandboxWorkspaceApplyRequest{Changes: ops}
	if prob := req.Validate(); prob != nil {
		t.Fatal(prob)
	}
	req.Edits = []api.SandboxFileEditRequest{{Path: "z", OldText: "a", NewText: &text, ExpectedSHA256: hash}}
	if req.Validate() == nil {
		t.Fatal("accepted both request forms")
	}
	for _, changes := range [][]change{
		{{Path: "a", OldText: "old", NewText: &text}},
		{{Operation: "move", Path: "a", To: "b"}},
		{{Operation: "create", Path: "a"}},
		{{Operation: "create", Path: "a", Content: &text, ExpectedSHA256: hash}},
		{{Operation: "delete", Path: "a", Content: &empty}},
		{{Operation: "delete", Path: "a", OldText: "a"}},
		{{Operation: "rename", Path: "a", To: "a"}},
		{{Operation: "rename", Path: "a"}},
		{{Operation: "rename", Path: "a", To: "../b"}},
		{{Operation: "edit", Path: "a", OldText: "x", NewText: &text, To: "d"}},
		{ops[0], ops[0]},
		{ops[2], {Operation: "delete", Path: "d"}},
	} {
		if (api.SandboxWorkspacePlanRequest{Changes: changes}).Validate() == nil {
			t.Fatalf("accepted %+v", changes)
		}
	}
	for _, c := range ops[1:] {
		c.ExpectedSHA256 = ""
		write := api.SandboxWorkspaceApplyRequest{Changes: []change{c}}
		if write.Validate() == nil {
			t.Fatal("accepted unguarded write", c)
		}
		write.DryRun = true
		if err := write.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	many := api.SandboxWorkspacePlanRequest{}
	for i := range 16 {
		many.Changes = append(many.Changes, change{Operation: "rename", Path: fmt.Sprintf("old%d", i), To: fmt.Sprintf("new%d", i)})
	}
	if prob := many.Validate(); prob != nil {
		t.Fatal(prob)
	}
	many.Changes = append(many.Changes, ops[0])
	if many.Validate() == nil {
		t.Fatal("missed 33rd path")
	}
}

func TestSandboxWorkspaceChangesDecode(t *testing.T) {
	empty := ""
	req := api.SandboxWorkspaceApplyRequest{Changes: []api.SandboxWorkspaceFileChange{{Operation: "create", Path: "a", Content: &empty}}}
	item := api.SandboxWorkspaceApplyItem{State: "applied", Operation: "create", SandboxFileEditResult: api.SandboxFileEditResult{Path: "a", Applied: true, AfterSHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}
	decode := func(i api.SandboxWorkspaceApplyItem) error {
		data, err := json.Marshal(api.SandboxWorkspaceApplyResult{State: "applied", Items: []api.SandboxWorkspaceApplyItem{i}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = api.DecodeSandboxWorkspaceApply(data, req)
		return err
	}
	if err := decode(item); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*api.SandboxWorkspaceApplyItem){
		func(i *api.SandboxWorkspaceApplyItem) { i.Operation = "delete" },
		func(i *api.SandboxWorkspaceApplyItem) { i.Matches = 1 },
		func(i *api.SandboxWorkspaceApplyItem) { i.AfterBytes = 1 },
		func(i *api.SandboxWorkspaceApplyItem) { i.AfterSHA256 = strings.Repeat("a", 64) },
		func(i *api.SandboxWorkspaceApplyItem) { i.BeforeSHA256 = i.AfterSHA256 },
		func(i *api.SandboxWorkspaceApplyItem) { i.To = "x" },
	} {
		bad := item
		mutate(&bad)
		if decode(bad) == nil {
			t.Fatal("accepted inconsistent receipt", bad)
		}
	}
}
