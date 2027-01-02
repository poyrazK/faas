package mcpmanagement

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// adr: 20270101160500 — a connection that names the sandbox toolset sees the
// tools of a whole sandbox task in its first listing.
func TestSandboxToolsetListsTheEssentialTools(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	list := func(toolsets ...string) []string {
		cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true,
			Toolsets: toolsets, MaxListedTools: DefaultMaxListedTools}, "2026-07-28")
		catalog, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return toolNamesOf(catalog.Tools)
	}
	names := list(ToolsetCore, ToolsetSandbox)
	if len(names) > DefaultMaxListedTools {
		t.Fatalf("listed %d tools, over the cap of %d", len(names), DefaultMaxListedTools)
	}
	for _, tool := range sandboxEssentialTools {
		if !slices.Contains(names, tool) {
			t.Errorf("%s is not listed", tool)
		}
	}
}
