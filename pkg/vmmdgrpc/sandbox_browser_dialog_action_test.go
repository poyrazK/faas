// adr: 20261206152828 §3 — an action's dialog answer reaches gregale-browser
// act as flags before any "--" value, its prompt text as base64, and only
// on the page action kinds.

package vmmdgrpc_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func dialogAction(kind string, d *vmmdpb.RunSandboxDialogAnswer) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, Dialog: d, TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000,
		Url: "https://example.com/", Ref: 3}
}

func TestDialogActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := func(kind string) []string {
		return []string{"gregale-browser", "act", kind, "--max-chars", "4000", "--timeout", "30"}
	}
	text := "-- Ada; rm -rf /"
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"dismiss", dialogAction("click", &vmmdpb.RunSandboxDialogAnswer{}), append(head("click"), "--dialog", "dismiss", "--ref", "3")},
		{"accept with text", dialogAction("navigate", &vmmdpb.RunSandboxDialogAnswer{Accept: true, Text: text}),
			append(head("navigate"), "--dialog", "accept", "--dialog-text-b64", base64.StdEncoding.EncodeToString([]byte(text)), "--", "https://example.com/")},
		{"snapshot answers an open dialog", dialogAction("snapshot", &vmmdpb.RunSandboxDialogAnswer{Accept: true}),
			append(head("snapshot"), "--dialog", "accept")},
		{"no answer", dialogAction("snapshot", nil), head("snapshot")},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	mcp := dialogAction(api.SandboxBrowserActionMCP, &vmmdpb.RunSandboxDialogAnswer{Accept: true})
	mcp.McpTool = "browser_snapshot"
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"mcp", mcp, "takes no dialog answer"},
		{"a capture read", dialogAction("console", &vmmdpb.RunSandboxDialogAnswer{}), "takes no dialog answer"},
		{"text with dismiss", dialogAction("click", &vmmdpb.RunSandboxDialogAnswer{Text: "x"}), "goes with dialog.accept"},
		{"text too long", dialogAction("click", &vmmdpb.RunSandboxDialogAnswer{Accept: true,
			Text: strings.Repeat("x", api.SandboxBrowserDialogTextMaxChars+1)}), "at most"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %q %q, want a refusal naming %q", tc.name, argv, problem, tc.want)
		}
	}
}
