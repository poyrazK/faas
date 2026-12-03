// adr: 20261202083459 §4 — an mcp action runs gregale-browser act mcp with
// its tool as a flag from a closed set and its arguments as one JSON object
// after "--", only with the names the tool takes; the screenshot tool keeps
// the viewport as the action's screenshot.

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

func mcpAction(tool, args string, screenshot bool) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: api.SandboxBrowserActionMCP, McpTool: tool, McpArguments: args,
		TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 20_000, Screenshot: screenshot}
}

func TestMCPActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := []string{"gregale-browser", "act", "mcp", "--max-chars", "20000", "--timeout", "30"}
	argv, problem := vmmdgrpc.SessionActionCommand(mcpAction("browser_click", `{"doubleClick":true,"target":"e12"}`, false), web)
	if want := append(slices.Clone(head), "--tool", "browser_click", "--", `{"doubleClick":true,"target":"e12"}`); problem != "" || !slices.Equal(argv, want) {
		t.Fatalf("click = %q %q, want %q", argv, problem, want)
	}
	argv, problem = vmmdgrpc.SessionActionCommand(mcpAction("browser_snapshot", "", false), web)
	if problem != "" || argv[len(argv)-1] != "{}" {
		t.Fatalf("snapshot without arguments = %q %q", argv, problem)
	}
	argv, problem = vmmdgrpc.SessionActionCommand(mcpAction(api.SandboxBrowserMCPScreenshotTool, "{}", true), web)
	if problem != "" || !slices.Contains(argv, "--screenshot") {
		t.Fatalf("screenshot = %q %q", argv, problem)
	}
	local := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkNone, Browser: true}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		wake fcvm.SandboxWakeRequest
		want string
	}{
		{"a code-running tool", mcpAction("browser_evaluate", `{"function":"() => 1"}`, false), web, "tool must be one of"},
		{"run_code", mcpAction("browser_run_code_unsafe", `{}`, false), web, "tool must be one of"},
		{"a file-writing argument", mcpAction("browser_snapshot", `{"filename":"/etc/x"}`, false), web, "takes only"},
		{"an argument of another tool", mcpAction("browser_click", `{"target":"e1","url":"https://x.test/"}`, false), web, "takes only"},
		{"not an object", mcpAction("browser_click", `["e1"]`, false), web, "JSON object"},
		{"a private url", mcpAction("browser_navigate", `{"url":"http://169.254.169.254/"}`, false), web, "public host"},
		{"a public url without web", mcpAction("browser_navigate", `{"url":"https://example.com/"}`, false), local, "localhost"},
		{"a tab on a private url", mcpAction("browser_tabs", `{"action":"new","url":"http://10.0.0.1/"}`, false), web, "public host"},
		{"an upload outside the workspace", mcpAction("browser_file_upload", `{"paths":["/etc/passwd"]}`, false), web, "/workspace"},
		{"a screenshot that is not kept", mcpAction(api.SandboxBrowserMCPScreenshotTool, `{}`, false), web, "screenshot"},
		{"a desktop session", mcpAction("browser_snapshot", `{}`, false), desktopWake(), "no browser actions"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, tc.wake); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %q %q, want a refusal naming %q", tc.name, argv, problem, tc.want)
		}
	}
}
