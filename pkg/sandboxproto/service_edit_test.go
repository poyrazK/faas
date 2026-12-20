package sandboxproto_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxServiceEditPolicy(t *testing.T) {
	r := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "api", Background: true, Argv: []string{"dev"}, TimeoutMillis: 60000, MaxOutputBytes: 4096, RestartOnEdit: []string{"src", "config/dev.yml"}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	d := api.SandboxStackService{SandboxServiceStartRequest: api.SandboxServiceStartRequest{Command: r.Argv, RestartOnEdit: r.RestartOnEdit}}
	stack := sandboxproto.Request{Op: sandboxproto.OpStackUp, TimeoutMillis: r.TimeoutMillis, MaxOutputBytes: r.MaxOutputBytes, Stack: &api.SandboxStackRequest{Services: map[string]api.SandboxStackService{"api": d}}}
	plan, err := stack.StackPlan()
	if err != nil || !slices.Equal(plan.Services["api"].RestartOnEdit, []string{"config/dev.yml", "src"}) || plan.Services["api"].RestartPolicy.Mode != "on_edit" {
		t.Fatal(plan, err)
	}
	for _, paths := range [][]string{{".."}, {"/src"}, {"./src"}, {"src/../app"}, {"src/"}, {"."}, {""}, {"src", "src"}, {"**/*.go"}, {"bad\npath"}, {strings.Repeat("x", 1024)}, {"1", "2", "3", "4", "5", "6", "7", "8", "9"}} {
		r.RestartOnEdit = paths
		d.RestartOnEdit = paths
		stack.Stack.Services["api"] = d
		if r.Validate() == nil || stack.Validate() == nil {
			t.Errorf("accepted %q", paths)
		}
	}
	r.RestartOnEdit = nil
	r.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_edit"}
	if r.Validate() == nil {
		t.Fatal("on_edit without paths")
	}
	r.RestartOnEdit = []string{"src"}
	for _, p := range []api.SandboxServiceRestartPolicy{{Mode: "never"}, {Mode: "on_edit", RestartOnOOM: true}, {Mode: "on_edit", RestartOnUnhealthy: true}} {
		r.RestartPolicy = &p
		if r.Validate() == nil {
			t.Fatal(p)
		}
	}
	r.RestartPolicy = nil
	r.Op, r.ServiceName = sandboxproto.OpExec, ""
	if r.Validate() == nil {
		t.Fatal("edit paths on exec")
	}
}

func TestSandboxServiceEditReceipts(t *testing.T) {
	notice := api.SandboxEditRestartNotice{Name: "api", State: "scheduled"}
	original := "new"
	req := api.SandboxWorkspaceApplyRequest{Edits: []api.SandboxFileEditRequest{{Path: "src/a", OldText: "old", NewText: &original, ExpectedSHA256: strings.Repeat("a", 64)}}}
	item := api.SandboxWorkspaceApplyItem{State: "applied", SandboxFileEditResult: api.SandboxFileEditResult{Path: "src/a", Applied: true, Matches: 1, BeforeBytes: 3, AfterBytes: 3, BeforeSHA256: req.Edits[0].ExpectedSHA256, AfterSHA256: strings.Repeat("b", 64)}}
	out := api.SandboxWorkspaceApplyResult{State: "applied", Items: []api.SandboxWorkspaceApplyItem{item}, ServiceRestarts: []api.SandboxEditRestartNotice{notice}}
	raw, _ := json.Marshal(out)
	if _, err := api.DecodeSandboxWorkspaceApply(raw, req); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]api.SandboxEditRestartNotice{{notice, notice}, {{Name: "api", State: "blocked", Reason: "private"}}, {{Name: "api", State: "unknown"}}, {{Name: "../x", State: "scheduled"}}} {
		out.ServiceRestarts = bad
		raw, _ = json.Marshal(out)
		if _, err := api.DecodeSandboxWorkspaceApply(raw, req); err == nil {
			t.Fatal(bad)
		}
	}
}
