// adr: 20261208072512 §4
package mcpmanagement

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The PDF tool sends its print options as the action's, and answers the
// file it wrote with the kept copy's pdf_url; bad options are refused
// before any action.
func TestBrowserPDFTool(t *testing.T) {
	f := newSandboxAPI()
	zero := 0
	f.actionAnswer = func(req api.SandboxActionRequest) api.SandboxActionResult {
		return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"path":"/workspace/a.pdf","bytes":2048}`),
			PDFURL: "/v1/sandboxes/sbx-ready/actions/1/pdf"}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	if names := listedTools(t, ctx, cs); !names[browserPDFTool] || toolsetOf[browserPDFTool] != ToolsetSandbox ||
		sandboxToolTimeouts[browserPDFTool] != browserToolTimeout {
		t.Fatalf("%s is not listed in the sandbox toolset", browserPDFTool)
	}
	res, out := desktopCall(t, cs, browserPDFTool, map[string]any{"sandbox_id": "sbx-ready", "path": "/workspace/a.pdf",
		"format": "A4", "landscape": true, "margin": map[string]any{"top": "1cm"}})
	if res.IsError || string(out["bytes"]) != "2048" || string(out["pdf_url"]) != `"/v1/sandboxes/sbx-ready/actions/1/pdf"` || len(f.actions) != 1 {
		t.Fatalf("pdf: %s", out)
	}
	if got := f.actions[0]; got.Kind != api.SandboxBrowserActionPDF || got.PDF == nil || got.PDF.Path != "/workspace/a.pdf" ||
		got.PDF.Format != "A4" || !got.PDF.Landscape || got.PDF.Margin == nil || got.PDF.Margin.Top != "1cm" {
		t.Fatalf("pdf action = %+v %+v", got, got.PDF)
	}
	for _, args := range []map[string]any{{"format": "B5"}, {"path": "/etc/a.pdf"}, {"scale": 5}} {
		args["sandbox_id"] = "sbx-ready"
		res, out := desktopCall(t, cs, browserPDFTool, args)
		if !res.IsError || toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%v: error %v (%s), want invalid_argument", args, res.IsError, out)
		}
	}
	if len(f.actions) != 1 {
		t.Fatalf("refused calls still sent %d actions", len(f.actions)-1)
	}
}
