// adr: 20261206194509 §6
package mcpmanagement

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The storage state tools send their workspace path as the action's, and
// answer the counts; a path outside /workspace is refused before any action.
func TestBrowserStorageStateTools(t *testing.T) {
	f := newSandboxAPI()
	zero := 0
	f.actionAnswer = func(req api.SandboxActionRequest) api.SandboxActionResult {
		if req.Kind == api.SandboxBrowserActionStorageStateImport {
			return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"cookies":3,"origins":1,"skipped":0}`)}
		}
		return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"path":"/workspace/storage-state.json","cookies":3,"origins":1,"bytes":900}`)}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, ctx, cs)
	for _, name := range []string{browserStorageStateImportTool, browserStorageStateExportTool} {
		if !names[name] || toolsetOf[name] != ToolsetSandbox || sandboxToolTimeouts[name] != browserToolTimeout {
			t.Fatalf("%s: listed %v, toolset %q, timeout %s", name, names[name], toolsetOf[name], sandboxToolTimeouts[name])
		}
	}

	res, out := desktopCall(t, cs, browserStorageStateImportTool, map[string]any{"sandbox_id": "sbx-ready", "path": "/workspace/s.json", "remove": true})
	if res.IsError || string(out["cookies"]) != "3" || len(f.actions) != 1 {
		t.Fatalf("import: %s", out)
	}
	if got := f.actions[0]; got.Kind != api.SandboxBrowserActionStorageStateImport || got.StorageState == nil ||
		*got.StorageState != (api.SandboxBrowserStorageState{Path: "/workspace/s.json", Remove: true}) {
		t.Fatalf("import action = %+v %+v", got, got.StorageState)
	}

	res, out = desktopCall(t, cs, browserStorageStateExportTool, map[string]any{"sandbox_id": "sbx-ready"})
	if res.IsError || string(out["path"]) != `"/workspace/storage-state.json"` || len(f.actions) != 2 {
		t.Fatalf("export: %s", out)
	}
	if got := f.actions[1]; got.Kind != api.SandboxBrowserActionStorageStateExport || got.StorageState != nil {
		t.Fatalf("export action = %+v %+v", got, got.StorageState)
	}

	for _, c := range []struct {
		tool string
		args map[string]any
		code string
	}{
		// The schema requires path, so the server refuses before the tool.
		{browserStorageStateImportTool, map[string]any{}, ""},
		{browserStorageStateImportTool, map[string]any{"path": "/etc/passwd"}, "invalid_argument"},
		{browserStorageStateExportTool, map[string]any{"path": "/root/s.json"}, "invalid_argument"},
	} {
		c.args["sandbox_id"] = "sbx-ready"
		res, out := desktopCall(t, cs, c.tool, c.args)
		if !res.IsError || (c.code != "" && toolErrorCode(t, out) != c.code) {
			t.Errorf("%s %v: error %v (%s), want invalid_argument", c.tool, c.args, res.IsError, out)
		}
	}
	if len(f.actions) != 2 {
		t.Fatalf("refused calls still sent %d actions", len(f.actions)-2)
	}
}
