// adr: 20261206152828 §2, §3 — a browser session keeps its dialog policy,
// and an action's dialog answer is checked where every browser action is
// and kept with its arguments.
package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestValidateSandboxActionDialogAnswer(t *testing.T) {
	for _, tc := range []struct {
		kind string
		a    agents.SandboxActionArgs
		want string
	}{
		{kind: "snapshot", a: agents.SandboxActionArgs{Dialog: &api.SandboxBrowserDialogAnswer{Accept: true, Text: "Ada"}}},
		{kind: "click", a: agents.SandboxActionArgs{Ref: 2, Dialog: &api.SandboxBrowserDialogAnswer{}}},
		{kind: "network", a: agents.SandboxActionArgs{Dialog: &api.SandboxBrowserDialogAnswer{}}, want: "takes no dialog answer"},
		{kind: "snapshot", a: agents.SandboxActionArgs{Dialog: &api.SandboxBrowserDialogAnswer{Text: "x"}}, want: "goes with dialog.accept"},
	} {
		got := agents.ValidateSandboxAction(tc.kind, tc.a, api.SandboxNetworkWeb, 30)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxAction(%s, %+v) = %q, want %q", tc.kind, tc.a, got, tc.want)
		}
	}
}

func TestSandboxKeepsDialogPolicyAndAnswers(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web", Dialogs: "leave"})
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || got.Dialogs != "leave" {
		t.Fatalf("read = %q, %v", got.Dialogs, err)
	}
	auto := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	if got, err := s.Sandbox(ctx, account, auto.ID); err != nil || got.Dialogs != "" {
		t.Fatalf("auto read = %q, %v", got.Dialogs, err)
	}
	args := agents.SandboxActionArgs{MaxChars: 4000, Dialog: &api.SandboxBrowserDialogAnswer{Accept: true, Text: "Ada"}}
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", args, "d-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if a.Args.Dialog == nil || *a.Args.Dialog != *args.Dialog {
		t.Fatalf("action args = %+v", a.Args.Dialog)
	}
	// A retry with another answer is another action.
	other := agents.SandboxActionArgs{MaxChars: 4000, Dialog: &api.SandboxBrowserDialogAnswer{}}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", other, "d-1", 10); err == nil {
		t.Fatal("a reused key with another dialog answer was accepted")
	}
}
