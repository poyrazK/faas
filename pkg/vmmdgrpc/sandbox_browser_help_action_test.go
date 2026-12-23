// adr: 20261202083459 amendment 1 — a browser's request_help runs a plain
// snapshot in the guest, so any agent base image takes it; only a known
// reason is accepted and it never reaches the command.

package vmmdgrpc_test

import (
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestBrowserHelpActionCommand(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	help := func(reason string) *vmmdpb.RunSandboxAction {
		return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: api.SandboxBrowserActionRequestHelp, Text: reason,
			TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
	}
	want := []string{"gregale-browser", "act", "snapshot", "--max-chars", "4000", "--timeout", "30"}
	for _, reason := range api.SandboxBrowserHelpReasons {
		if argv, problem := vmmdgrpc.SessionActionCommand(help(reason), web); problem != "" || !slices.Equal(argv, want) {
			t.Errorf("%s = %q %q, want %q", reason, argv, problem, want)
		}
	}
	for _, reason := range []string{"", "bored", "payment --flag"} {
		if argv, problem := vmmdgrpc.SessionActionCommand(help(reason), web); !strings.Contains(problem, "needs reason") {
			t.Errorf("%q = %q %q, want a refusal", reason, argv, problem)
		}
	}
}
