// adr: 20261210083758 §4
package mcpmanagement

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The extract tool sends its integration, model, schema and page part as
// the action's, answers the data, and passes an extraction's own failure
// code through; bad arguments are refused before any action.
func TestBrowserExtractTool(t *testing.T) {
	f := newSandboxAPI()
	zero, one := 0, 1
	fail := false
	f.actionAnswer = func(req api.SandboxActionRequest) api.SandboxActionResult {
		if fail {
			return api.SandboxActionResult{ExitCode: &one, Output: `{"code":"sandbox_extract_invalid_output","detail":"the answer does not match"}`}
		}
		return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"data":{"price":5},"url":"https://e.com/",` +
			`"integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"gpt-4o-mini","usage":{"input_tokens":9,"output_tokens":2,"calls":1}}`)}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	if names := listedTools(t, ctx, cs); !names[browserExtractTool] || toolsetOf[browserExtractTool] != ToolsetSandbox ||
		sandboxToolTimeouts[browserExtractTool] <= browserToolTimeout {
		t.Fatalf("%s is not listed in the sandbox toolset with its own timeout", browserExtractTool)
	}
	args := func() map[string]any {
		return map[string]any{"sandbox_id": "sbx-ready", "integration_id": "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", "model": "gpt-4o-mini",
			"selector": "main", "schema": map[string]any{"type": "object", "properties": map[string]any{"price": map[string]any{"type": "number"}}}}
	}
	res, out := desktopCall(t, cs, browserExtractTool, args())
	if res.IsError || string(out["data"]) != `{"price":5}` || len(f.actions) != 1 {
		t.Fatalf("extract: %s", out)
	}
	if got := f.actions[0]; got.Kind != api.SandboxBrowserActionExtract || got.Extract == nil || got.Extract.Selector != "main" ||
		got.Extract.Model != "gpt-4o-mini" || len(got.Extract.Schema) == 0 {
		t.Fatalf("extract action = %+v %+v", got, got.Extract)
	}
	fail = true
	if res, out := desktopCall(t, cs, browserExtractTool, args()); !res.IsError || toolErrorCode(t, out) != "sandbox_extract_invalid_output" {
		t.Fatalf("a failed extraction: %v %s", res.IsError, out)
	}
	for _, change := range []map[string]any{{"integration_id": "x"}, {"model": ""}, {"schema": map[string]any{"type": "array"}}} {
		a := args()
		for k, v := range change {
			a[k] = v
		}
		res, out := desktopCall(t, cs, browserExtractTool, a)
		if !res.IsError || toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%v: error %v (%s), want invalid_argument", change, res.IsError, out)
		}
	}
	if len(f.actions) != 2 {
		t.Fatalf("refused calls still sent %d actions", len(f.actions)-2)
	}
}
