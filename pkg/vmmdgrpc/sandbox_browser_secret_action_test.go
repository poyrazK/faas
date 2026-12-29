// adr: 20261202083459 amendment 2 — vmmd opens a browser's type_secret
// credential for the action, hands the guest its value on standard input
// and its sites as flags, and marks a one-time code; the value is in no
// argument and a bad name or field never opens one.

package vmmdgrpc_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestBrowserTypeSecretActionCommand(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	secret := func(ref int32, name string) *vmmdpb.RunSandboxAction {
		return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: api.SandboxBrowserActionTypeSecret, Ref: ref, Text: name, Submit: true,
			TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
	}
	want := []string{"gregale-browser", "act", "type_secret", "--max-chars", "4000", "--timeout", "30", "--ref", "4", "--submit", "--name", "crm"}
	if argv, problem := vmmdgrpc.SessionActionCommand(secret(4, "crm"), web); problem != "" || !slices.Equal(argv, want) {
		t.Errorf("command = %q %q, want %q", argv, problem, want)
	}
	for _, bad := range []*vmmdpb.RunSandboxAction{secret(0, "crm"), secret(4, ""), secret(4, "--site evil.example"), secret(4, "CRM")} {
		if argv, problem := vmmdgrpc.SessionActionCommand(bad, web); problem == "" {
			t.Errorf("ref %d name %q = %q, want a refusal", bad.GetRef(), bad.GetText(), argv)
		}
	}
}

// secretVMM opens typed credentials and records what the guest was given.
type secretVMM struct {
	*taskVMM
	input string
}

func (v *secretVMM) SandboxTypedCredential(_ fcvm.SandboxWakeRequest, name string, _ time.Time) (string, []string, bool, error) {
	if name == "gone" {
		return "", nil, false, errors.New("no such credential")
	}
	return "hunter2-value", []string{"crm.example", "*.sso.example"}, name == "crm-2fa", nil
}

func (v *secretVMM) RunSandboxTaskInput(_ context.Context, _, _ string, argv []string, input []byte, _ time.Duration, _ int64) (fcvm.SandboxTaskResult, error) {
	v.tmu.Lock()
	defer v.tmu.Unlock()
	v.argv, v.input = argv, string(input)
	return fcvm.SandboxTaskResult{Output: []byte(`{"title":"E"}`)}, nil
}

func TestRunSandboxTypesABrowserSecret(t *testing.T) {
	vmm := &secretVMM{taskVMM: &taskVMM{sandboxRunVMM: newSandboxRunVMM()}}
	cli := newSandboxRunClient(t, vmm, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(browserStart(true)); err != nil {
		t.Fatal(err)
	}
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil })
	for _, name := range []string{"crm", "crm-2fa", "gone"} {
		if err := stream.Send(action(name, func(a *vmmdpb.RunSandboxAction) {
			a.Kind, a.Url, a.Ref, a.Text = api.SandboxBrowserActionTypeSecret, "", 4, name
		})); err != nil {
			t.Fatal(err)
		}
		done := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetActionDone().GetActionId() == name }).GetActionDone()
		if name == "gone" {
			if done.GetError() == "" {
				t.Errorf("a credential that cannot be opened ended %+v", done)
			}
			continue
		}
		vmm.tmu.Lock()
		argv, input := strings.Join(vmm.argv, " "), vmm.input
		vmm.tmu.Unlock()
		if done.GetError() != "" || input != "hunter2-value" || strings.Contains(argv, input) ||
			!strings.Contains(argv, "--name "+name+" --site crm.example --site *.sso.example") ||
			strings.Contains(argv, "--code") != (name == "crm-2fa") {
			t.Errorf("%s: argv %q input %q done %+v", name, argv, input, done)
		}
	}
}
