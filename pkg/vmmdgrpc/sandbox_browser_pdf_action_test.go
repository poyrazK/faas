// adr: 20261208072512 §1, §2 — a pdf action reaches gregale-browser act
// with its workspace path as a flag and its print options as one JSON
// object after "--", re-encoded from the validated fields; full_page is a
// flag beside --screenshot. Bad options, a screenshot on pdf, options on
// another kind and full_page without a screenshot are refused.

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

func pdfAction(opts string) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: api.SandboxBrowserActionPDF, Pdf: []byte(opts), TimeoutMs: 30_000,
		MaxOutputBytes: 4096, MaxChars: 4000}
}

func TestPDFActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := []string{"gregale-browser", "act", "pdf", "--max-chars", "4000", "--timeout", "30"}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"the defaults", pdfAction(""), append(slices.Clone(head), "--path", api.SandboxBrowserPDFDefaultPath, "--", "{}")},
		{"options and a path", pdfAction(`{"path":"/workspace/out/a.pdf","format":"A4","landscape":true,"margin":{"top":"1cm"},"unknown":1}`),
			append(slices.Clone(head), "--path", "/workspace/out/a.pdf", "--", `{"format":"A4","landscape":true,"margin":{"top":"1cm"}}`)},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	shot := pdfAction("")
	shot.Screenshot = true
	onClick := &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: "click", Ref: 2, Pdf: []byte(`{}`), TimeoutMs: 30_000,
		MaxOutputBytes: 4096, MaxChars: 4000}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"not JSON", pdfAction(`[1]`), "not a JSON object"},
		{"a bad format", pdfAction(`{"format":"B5"}`), "pdf.format"},
		{"outside the workspace", pdfAction(`{"path":"/root/a.pdf"}`), "under /workspace"},
		{"a screenshot", shot, "takes no screenshot"},
		{"options on a click", onClick, "takes no pdf"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web); !strings.Contains(problem, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
}

func TestFullPageScreenshotFlag(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	a := &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: "snapshot", Screenshot: true, FullPage: true, TimeoutMs: 30_000,
		MaxOutputBytes: 4096, MaxChars: 4000}
	argv, problem := vmmdgrpc.SessionActionCommand(a, web)
	if problem != "" || !slices.Contains(argv, "--full-page") || !slices.Contains(argv, "--screenshot") {
		t.Fatalf("full page = %q %q", argv, problem)
	}
	a.Screenshot = false
	if _, problem := vmmdgrpc.SessionActionCommand(a, web); !strings.Contains(problem, "goes with screenshot") {
		t.Fatalf("full page without a screenshot: %q", problem)
	}
	a.Kind, a.Screenshot, a.McpTool, a.McpArguments = api.SandboxBrowserActionMCP, true, api.SandboxBrowserMCPScreenshotTool, "{}"
	if _, problem := vmmdgrpc.SessionActionCommand(a, web); !strings.Contains(problem, "takes no full_page") {
		t.Fatalf("full page on mcp: %q", problem)
	}
}
