// adr: 20261026152009
package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sort"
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
// A fully consented hosted catalog is about 58 KB with preview inspection.
const coreCatalogBudget = 58 << 10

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
	backend := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(backend.Close)
	noCLI := func(context.Context, []string, []byte) (LocalCLIResult, error) { return LocalCLIResult{}, nil }
	opts := Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, LocalCLI: noCLI, Toolsets: toolsets}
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
		core, err := json.Marshal(connectionCatalog(t, []string{ToolsetCore}, hosted))
		if err != nil {
			t.Fatal(err)
		}
		all, err := json.Marshal(connectionCatalog(t, []string{ToolsetAll}, hosted))
		if err != nil {
			t.Fatal(err)
		}
		if len(core) > coreCatalogBudget {
			t.Errorf("hosted=%v: core catalog is %d bytes, over the %d-byte budget", hosted, len(core), coreCatalogBudget)
		}
		t.Logf("hosted=%v catalog bytes: core %d, all %d", hosted, len(core), len(all))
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
