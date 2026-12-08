package mcpmanagement

// Browser logins in and out of a session on the hosted MCP server
// (ADR-20261206194509 §6): import reads a Playwright storageState file the
// caller wrote with gregale_write_sandbox_file; export writes one and
// answers its path and counts, never cookie values. Gregale keeps no copy.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

type browserStorageStateImportArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Path      string `json:"path" jsonschema:"The storageState JSON file under /workspace"`
	Remove    bool   `json:"remove,omitempty" jsonschema:"Delete the file once it is read"`
}

type browserStorageStateExportArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Path      string `json:"path,omitempty" jsonschema:"Where to write it under /workspace; /workspace/storage-state.json by default"`
}

const (
	browserStorageStateImportTool = "gregale_sandbox_browser_storage_state_import"
	browserStorageStateExportTool = "gregale_sandbox_browser_storage_state_export"
)

func init() {
	for _, name := range []string{browserStorageStateImportTool, browserStorageStateExportTool} {
		toolsetOf[name] = ToolsetSandbox
		toolCapability[name] = sandboxCapability
		sandboxForegroundTools[name] = true
		sandboxToolTimeouts[name] = browserToolTimeout
	}
}

func registerSandboxBrowserStorageState(s *mcp.Server, m *management) {
	limits := fmt.Sprintf(" The file is at most %d MiB, %d cookies and %d origins.", api.SandboxBrowserStorageStateMaxBytes>>20,
		api.SandboxBrowserStorageStateCookiesMax, api.SandboxBrowserStorageStateOriginsMax)
	registerTool(s, m, browserStorageStateImportTool, "Load logins into a browser session from a Playwright storageState file in its workspace (cookies, and localStorage per origin), on top of the browser's own. Write the file first with gregale_write_sandbox_file. Answers how many cookies and origins it applied; expired or malformed cookies are skipped."+limits, false,
		func(ctx context.Context, a browserStorageStateImportArgs) (any, error) {
			return m.browserStorageStateCall(ctx, a.SandboxID, api.SandboxBrowserActionStorageStateImport, api.SandboxBrowserStorageState{Path: a.Path, Remove: a.Remove})
		})
	registerTool(s, m, browserStorageStateExportTool, "Save a browser session's logins as a Playwright storageState file in its workspace: its cookies, and the localStorage of the origins it has visited. Answers the path and counts, not the values; the file holds session cookies, so keep it like a password and delete it with gregale_remove_sandbox_file when done."+limits, false,
		func(ctx context.Context, a browserStorageStateExportArgs) (any, error) {
			return m.browserStorageStateCall(ctx, a.SandboxID, api.SandboxBrowserActionStorageStateExport, api.SandboxBrowserStorageState{Path: a.Path})
		})
}

// browserStorageStateCall runs a storage state action, waits for its end
// and answers its counts.
func (m *management) browserStorageStateCall(ctx context.Context, id, kind string, s api.SandboxBrowserStorageState) (any, error) {
	if err := validateSegment(id, "sandbox_id"); err != nil {
		return nil, err
	}
	state := &s
	if s == (api.SandboxBrowserStorageState{}) {
		state = nil
	}
	if problem := api.ValidateSandboxBrowserStorageState(kind, state); problem != "" {
		return nil, invalid("invalid_argument", problem)
	}
	accepted, err := m.client.CreateSandboxAction(ctx, id, api.SandboxActionRequest{Kind: kind, StorageState: state})
	if err != nil {
		return nil, err
	}
	res, err := m.waitBrowserAction(ctx, id, accepted.Seq)
	if err != nil {
		return nil, err
	}
	if err := browserActionEndStatus(res); err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(res.Result, &out); err != nil {
		return nil, invalid("invalid_response", "the browser answered an unreadable result")
	}
	out["sandbox_id"], out["seq"] = id, res.Seq
	return out, nil
}
