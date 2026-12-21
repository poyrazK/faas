// adr: 20261026152009
package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// coreCatalogBudget bounds the tools/list bytes an agent loads with --tools
// core. Raise it deliberately: every byte is paid on every turn.
// Includes structured output envelopes and the five read-only saved-plan and
// action-recovery tools, and gregale_wait_for_approval, which an agent key needs
// the moment a request is answered approval_required (ADR-20261104140058).
// Raised from 68 KB on 2026-11-12 for gregale_agent_activity,
// gregale_plan_undo and gregale_apply_undo (about 8 KB): an agent on the
// default catalog must be able to see and reverse its own changes
// (ADR-20261112080601). Raised to 76 KB on 2026-11-13 for
// gregale_agent_budget (about 1.3 KB): an agent checks what it may still
// commit before it plans (ADR-20261111114059, amendment 2026-11-13).
// Lowered to 52 KB on 2026-11-13: output schemas describe successes only,
// and the error contract is served once (ADR-20261103193000, amendment
// 2026-11-13). gregale_search_docs and gregale_get_docs_page added about
// 2 KB on 2026-11-16: an agent looks up how Gregale works before it acts
// (ADR-20261116183445). The fully consented hosted catalog is about 49.7 KB.
// Raised to 54 KB on 2026-11-25 for tool titles (about 1.2 KB): the Claude
// Connectors Directory requires a title on every tool, and clients show it
// instead of the name. The fully consented hosted core is about 52.9 KB.
// Raised to 56 KB on 2026-11-26 for annotations.title (about 1.2 KB): the
// directory's submission check reads the title from the annotations, not the
// top-level field. PR URL review fits this budget by serving full verification
// and embedded problem schemas as shared resources.
// Exact protected preview requests add a small schema to the core catalog.
// After sharing preview inputs, inlining single-use output definitions and
// shortening field guidance, keep the same tools within 56 KiB.
const coreCatalogBudget = 56 << 10

// Clients that pass just names, descriptions and input schemas to a model
// benefit from a separate limit, independent of result schema size.
const coreFunctionBudget = 28 << 10

// The client fixture must know about deferred writes even when the
// read-only server correctly omits them from its initial listing.
func TestManagementWriteToolInventory(t *testing.T) {
	var writes []string
	for _, tool := range toolsetCatalog(t, nil) {
		if tool.Annotations == nil {
			t.Fatalf("missing annotations: %s", tool.Name)
		}
		if !tool.Annotations.ReadOnlyHint {
			writes = append(writes, tool.Name)
		}
	}
	sort.Strings(writes)
	path := filepath.Join("testdata", "write_tools.txt")
	want := strings.Join(writes, "\n") + "\n"
	if os.Getenv("UPDATE_GREGALE_WRITE_TOOLS") == "1" {
		if err := os.WriteFile(path, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("write inventory changed (%v). Run UPDATE_GREGALE_WRITE_TOOLS=1 go test ./pkg/mcpmanagement -run '^TestManagementWriteToolInventory$' -count=1", err)
	}
}

func TestReadOnlyCoreCatalogMatchesStdioContract(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	noCLI := func(context.Context, []string, []byte) (LocalCLIResult, error) { return LocalCLIResult{}, nil }
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, LocalCLI: noCLI}, "2026-07-28")
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range catalog.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("read-only core exposes mutation %s", tool.Name)
		}
	}
	for _, name := range []string{"gregale_get_saved_plan", "gregale_check_plan", "gregale_list_actions", "gregale_get_action", "gregale_get_action_outcome", "gregale_get_request_evidence", previewReviewTool, incidentRepairStatusTool} {
		if !slices.ContainsFunc(catalog.Tools, func(tool *mcp.Tool) bool { return tool.Name == name }) {
			t.Errorf("default read-only core is missing %s", name)
		}
	}
}

func TestCoreDiscoveryOutputFields(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		tools := connectionCatalog(t, []string{ToolsetCore}, hosted)
		for name, fields := range map[string][]string{
			"gregale_context":         {"workflow_tools", "workflow_next", "access", "server_version"},
			"gregale_get_health":      {"triage", "serving_deployment_ids", "routes"},
			"gregale_get_logs":        {"source", "truncated", "items"},
			"gregale_wait_deployment": {"pending", "terminal"},
			"gregale_search_docs":     {"results"},
			"gregale_get_docs_page":   {"markdown"},
		} {
			i := slices.IndexFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == name })
			if i < 0 {
				t.Fatalf("hosted=%v: missing %s", hosted, name)
			}
			var schema struct{ Properties map[string]json.RawMessage }
			if err := json.Unmarshal(mustJSON(t, tools[i].OutputSchema), &schema); err != nil {
				t.Fatal(err)
			}
			for _, field := range fields {
				if schema.Properties[field] == nil {
					t.Errorf("hosted=%v: %s missing output field %q", hosted, name, field)
				}
			}
		}
	}
}

func TestCoreRecoveryToolsOnLocalAndHostedConnections(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		catalog := connectionCatalog(t, []string{ToolsetCore}, hosted)
		for _, name := range []string{listFirstGitPreviewsTool, "gregale_get_saved_plan", "gregale_check_plan", "gregale_list_actions", "gregale_get_action", "gregale_get_action_outcome"} {
			i := slices.IndexFunc(catalog, func(tool *mcp.Tool) bool { return tool.Name == name })
			if i < 0 || catalog[i].Annotations == nil || !catalog[i].Annotations.ReadOnlyHint {
				t.Errorf("hosted=%v: %s is missing or not read-only", hosted, name)
			}
		}
	}
}

func TestProvisionIncludesReadOnlyActionHistory(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		catalog := connectionCatalog(t, []string{ToolsetProvision}, hosted)
		for _, name := range []string{"gregale_list_actions", "gregale_get_action"} {
			i := slices.IndexFunc(catalog, func(tool *mcp.Tool) bool { return tool.Name == name })
			if i < 0 || catalog[i].Annotations == nil || !catalog[i].Annotations.ReadOnlyHint {
				t.Errorf("hosted=%v: %s is missing or not read-only", hosted, name)
			}
		}
	}
}

// toolsetCatalog lists the tools of a local connection and of a fully
// consented hosted grant (ADR-20261026195952) together: some tools exist on
// only one of them.
func toolsetCatalog(t *testing.T, toolsets []string) []*mcp.Tool {
	t.Helper()
	if toolsets == nil {
		toolsets = []string{ToolsetAll}
	}
	tools := connectionCatalog(t, toolsets, false)
	for _, tool := range connectionCatalog(t, toolsets, true) {
		if !slices.ContainsFunc(tools, func(listed *mcp.Tool) bool { return listed.Name == tool.Name }) {
			tools = append(tools, tool)
		}
	}
	return tools
}

func connectionCatalog(t *testing.T, toolsets []string, hosted bool) []*mcp.Tool {
	t.Helper()
	return connectionCatalogWithLimit(t, toolsets, hosted, 0)
}

func connectionCatalogWithLimit(t *testing.T, toolsets []string, hosted bool, limit int) []*mcp.Tool {
	t.Helper()
	backend := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(backend.Close)
	opts := catalogOptions(t, backend.URL, toolsets, hosted)
	opts.MaxListedTools = limit
	cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	var tools []*mcp.Tool
	params := &mcp.ListToolsParams{}
	for {
		page, err := cs.ListTools(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		tools = append(tools, page.Tools...)
		if page.NextCursor == "" {
			return tools
		}
		params.Cursor = page.NextCursor
	}
}

func catalogOptions(t *testing.T, apiBase string, toolsets []string, hosted bool) Options {
	t.Helper()
	noCLI := func(context.Context, []string, []byte) (LocalCLIResult, error) { return LocalCLIResult{}, nil }
	opts := Options{APIBase: apiBase, Token: testToken, AllowWrites: true, LocalCLI: noCLI, Toolsets: toolsets}
	if hosted {
		opts.AllowToolPublishing = true
		opts.AllowToolInvocation = true
		opts.AllowPrivateToolInvocation = true
		store, err := newUploadStore(filepath.Join(t.TempDir(), "uploads"), "https://api.gregale.test/mcp")
		if err != nil {
			t.Fatal(err)
		}
		opts.Environments = &EnvironmentConsent{DefaultWrite: true, Named: map[string]EnvironmentGrant{}}
		opts.Capabilities, opts.uploads = []string{api.ScopeSecretsRequest, api.ScopeStorageManage, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeEnvWrite, api.ScopeUsageRead}, store
	}
	return opts
}

func toolNamesOf(tools []*mcp.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func TestEveryToolHasAToolset(t *testing.T) {
	// Request-scoped hosted catalogs filter the SDK's page. Fail before the
	// SDK default page becomes too small to produce a complete focused list.
	if len(toolsetOf) >= mcp.DefaultPageSize {
		t.Fatal("hosted catalog selection needs pagination")
	}
	listed := toolNamesOf(toolsetCatalog(t, nil))
	for _, name := range listed {
		if _, ok := toolsetOf[name]; !ok {
			t.Errorf("%s has no toolset; add it to toolsetOf", name)
		}
	}
	for name := range toolsetOf {
		if !slices.Contains(listed, name) {
			t.Errorf("toolsetOf names %s, which no connection registers", name)
		}
	}
}

func TestBackupRefreshApplyToolsRequireHostedConnection(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		names := toolNamesOf(connectionCatalog(t, []string{ToolsetOperate}, hosted))
		for _, tool := range []string{applyPostgresBackupRefreshTool, applyEnvironmentBackupBatchTool} {
			if listed := slices.Contains(names, tool); listed != hosted {
				t.Errorf("%s listed=%v for hosted=%v", tool, listed, hosted)
			}
		}
	}
}

func TestToolsetsListOnlySelectedTools(t *testing.T) {
	for _, selected := range [][]string{{ToolsetCore}, {ToolsetRelease}, {ToolsetDiagnose}, {ToolsetProvision}, {ToolsetOperate}, {ToolsetExecute}, {ToolsetBuildTools}, {ToolsetRegistry}, {ToolsetInvoke}, {ToolsetCore, ToolsetDiagnose}} {
		var want []string
		for name := range toolsetOf {
			if slices.ContainsFunc(selected, func(set string) bool { return toolsetIncludes(name, set) }) {
				want = append(want, name)
			}
		}
		sort.Strings(want)
		if got := toolNamesOf(toolsetCatalog(t, selected)); !slices.Equal(got, want) {
			t.Errorf("toolsets %v listed %v, want %v", selected, got, want)
		}
	}
}

func TestCoreCatalogStaysSmall(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		core := connectionCatalog(t, []string{ToolsetCore}, hosted)
		checkCatalogBudget(t, hosted, "core", core)
		all := connectionCatalog(t, []string{ToolsetAll}, hosted)
		t.Logf("hosted=%v catalog bytes: core %d, all %d", hosted, len(mustJSON(t, core)), len(mustJSON(t, all)))

		// The initial deferred catalog includes the search tool. Check the
		// actual listing so dropping a pinned tool cannot buy back space.
		initial := connectionCatalogWithLimit(t, []string{ToolsetAll}, hosted, DefaultMaxListedTools)
		checkCatalogBudget(t, hosted, "deferred", initial)
		want := append(toolNamesOf(core), findToolsName)
		slices.Sort(want)
		if got := toolNamesOf(initial); !slices.Equal(got, want) {
			t.Errorf("hosted=%v deferred catalog = %v, want core plus search %v", hosted, got, want)
		}
	}
}

func checkCatalogBudget(t *testing.T, hosted bool, label string, tools []*mcp.Tool) {
	t.Helper()
	type function struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema any    `json:"inputSchema"`
	}
	functions := make([]function, 0, len(tools))
	for _, tool := range tools {
		functions = append(functions, function{tool.Name, tool.Description, tool.InputSchema})
	}
	catalogBytes, functionBytes := len(mustJSON(t, tools)), len(mustJSON(t, functions))
	t.Logf("hosted=%v %s tools=%d function bytes=%d remaining catalog bytes=%d", hosted, label, len(tools), functionBytes, coreCatalogBudget-catalogBytes)
	if catalogBytes > coreCatalogBudget {
		t.Errorf("hosted=%v %s catalog is %d bytes, over the %d-byte budget", hosted, label, catalogBytes, coreCatalogBudget)
	}
	if functionBytes > coreFunctionBudget {
		t.Errorf("hosted=%v %s functions are %d bytes, over the %d-byte budget", hosted, label, functionBytes, coreFunctionBudget)
	}
}

func TestParseToolsets(t *testing.T) {
	for spec, want := range map[string][]string{
		"":                     {ToolsetCore},
		"all":                  {ToolsetAll},
		"core":                 {"core"},
		" diagnose , core ":    {"core", "diagnose"},
		"core,core,release":    {"core", "release"},
		"provision,core":       {"core", "provision"},
		"execute,core":         {"core", "execute"},
		"build-tools,core":     {"build-tools", "core"},
		"core,all":             {ToolsetAll},
		"release,diagnose,all": {ToolsetAll},
	} {
		got, err := ParseToolsets(spec)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseToolsets(%q) = %v, %v; want %v", spec, got, err, want)
		}
	}
	for _, spec := range []string{"cor", "core,", "core,deploy", "ALL"} {
		if _, err := ParseToolsets(spec); err == nil {
			t.Errorf("ParseToolsets(%q) accepted an unknown toolset", spec)
		}
	}
}

func TestUnlistedToolsCannotBeCalled(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(backend.Close)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetCore}}, "2026-07-28")
	result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_incident_bundle", Arguments: map[string]any{"app": "alpha"}})
	if err == nil && (result == nil || !result.IsError) {
		t.Fatal("a tool outside the selected toolsets was callable")
	}
}
