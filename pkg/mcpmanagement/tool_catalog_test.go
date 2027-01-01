package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/productcap"
)

// The full write catalog is larger than clients that cap tools at 128 accept.
// Above the cap the server lists core plus gregale_find_tools, and a search
// adds its matches to the listing.
func TestFindToolsAddsDeferredTools(t *testing.T) {
	const limit = 48
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}, MaxListedTools: limit}, "2026-07-28")
	names := func() []string {
		catalog, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return toolNamesOf(catalog.Tools)
	}
	listed := names()
	if len(listed) > limit || !slices.Contains(listed, findToolsName) || !slices.Contains(listed, "gregale_plan_promotion") ||
		!slices.Contains(listed, previewReviewTool) || slices.Contains(listed, "gregale_get_postgres_schema") {
		t.Fatalf("deferred catalog=%v", listed)
	}
	out := callTool(t, ctx, cs, findToolsName, map[string]any{"query": "postgres schema", "limit": 3}, false)
	var found []foundTool
	if err := json.Unmarshal(out["tools"], &found); err != nil || len(found) == 0 || found[0].Name != "gregale_get_postgres_schema" {
		t.Fatalf("found=%s", out)
	}
	if !slices.Contains(names(), "gregale_get_postgres_schema") {
		t.Fatal("found tool is not listed")
	}
	// A found tool runs through the normal handler (here the backend 404s).
	callTool(t, ctx, cs, "gregale_get_postgres_schema", map[string]any{"app": "alpha", "database": "main"}, true)

	// Searches past the cap drop the oldest found tools from the listing.
	for _, q := range []string{"cron", "domain", "bucket", "rollout", "flag", "budget", "experiment", "schema", "worker", "trace"} {
		callTool(t, ctx, cs, findToolsName, map[string]any{"query": q, "limit": 20}, false)
	}
	if got := names(); len(got) > limit {
		t.Fatalf("listing grew past the cap: %d", len(got))
	}
	out = callTool(t, ctx, cs, findToolsName, map[string]any{"query": "zzzz-nothing"}, false)
	if !strings.Contains(string(out["note"]), "No unlisted tool") {
		t.Fatalf("empty search=%s", out)
	}
}

func TestSmallCatalogListsEverything(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	list := func(limit int) []string {
		opts := Options{APIBase: backend.URL, Token: testToken, MaxListedTools: limit}
		cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
		catalog, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return toolNamesOf(catalog.Tools)
	}
	names := list(DefaultMaxListedTools)
	if slices.Contains(names, findToolsName) || !slices.Contains(names, "gregale_get_request_evidence") || !slices.Contains(names, previewReviewTool) ||
		!slices.Contains(names, incidentRepairStatusTool) || !slices.Equal(names, list(0)) {
		t.Fatalf("core catalog=%v", names)
	}
}

func TestToolCapabilitiesNameRealToolsAndCapabilities(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, c := range catalog.Capabilities {
		ids[c.ID] = true
	}
	for tool, capability := range toolCapability {
		if _, ok := toolsetOf[tool]; !ok || !ids[capability] {
			t.Errorf("%s -> %s: unknown tool or capability", tool, capability)
		}
	}
}

// Preview tools are left out for an account whose capability is hidden or
// disabled; a failed capabilities read hides nothing.
func TestUnavailableCapabilitiesHideTheirTools(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		status int
		listed bool
	}{
		"hidden":   {body: `{"plan":"free","capabilities":[{"key":"incidents","enabled":false},{"key":"issues","enabled":false},{"key":"ai-gateway","enabled":false},{"key":"ai-model-comparisons","enabled":false},{"key":"ai-task-canaries","enabled":false},{"key":"ai-task-studies","enabled":false}],"hidden_capabilities":["agents","agent-insights","disposable-runs","log-search","product-analytics","saved-insights","application-auth","native-postgres-operations","web-agents"]}`, status: 200},
		"released": {body: `{"plan":"pro","capabilities":[{"key":"incidents","enabled":true},{"key":"issues","enabled":true},{"key":"ai-gateway","enabled":true},{"key":"ai-model-comparisons","enabled":true},{"key":"ai-task-canaries","enabled":true},{"key":"ai-task-studies","enabled":true}]}`, status: 200, listed: true},
		"failed":   {status: 503, listed: true},
	} {
		t.Run(name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/capabilities" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer backend.Close()
			cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, HideUnavailableCapabilities: true, LocalCLI: func(context.Context, []string, []byte) (LocalCLIResult, error) { return LocalCLIResult{}, nil }}, "2026-07-28")
			catalog, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			names := toolNamesOf(catalog.Tools)
			for tool := range toolCapability {
				want := tc.listed && tool != applyPostgresBackupRefreshTool && tool != applyEnvironmentBackupBatchTool
				if listed := slices.Contains(names, tool); listed != want {
					t.Errorf("%s listed=%v, want %v", tool, listed, want)
				}
			}
			if !slices.Contains(names, "gregale_get_logs") {
				t.Error("an ungated tool was hidden")
			}
		})
	}
}

// A long tool description is shortened on a rune boundary: a byte cut inside
// a multi-byte rune would send invalid UTF-8 to the client.
func TestFirstSentenceCutsOnARuneBoundary(t *testing.T) {
	got := firstSentence(strings.Repeat("é", 200))
	if !utf8.ValidString(got) || len(got) > 240 || !strings.HasSuffix(got, "...") {
		t.Errorf("firstSentence = %d bytes, valid UTF-8 %v", len(got), utf8.ValidString(got))
	}
}

// ADR-20261209094558: apid hides sandbox-checkpoints and
// sandbox-named-volumes while their switch is off; each hides only its own
// tools, and the rest of the sandbox toolset stays.
func TestSandboxSubCapabilitiesHideOnlyTheirTools(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plan":"pro","capabilities":[],"hidden_capabilities":["sandbox-checkpoints"]}`))
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}, HideUnavailableCapabilities: true}, "2026-07-28")
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := toolNamesOf(catalog.Tools)
	for _, tc := range []struct {
		tool   string
		listed bool
	}{
		{"gregale_create_sandbox_checkpoint", false},
		{"gregale_start_sandbox_checkpoint", false},
		{"gregale_list_sandbox_checkpoints", false},
		{"gregale_create_sandbox_volume", true},
		{"gregale_list_sandbox_volumes", true},
		{"gregale_create_sandbox", true},
	} {
		if got := slices.Contains(names, tc.tool); got != tc.listed {
			t.Errorf("%s listed = %t, want %t", tc.tool, got, tc.listed)
		}
	}
}

// ADR-20261215080439 amendment 4: starting a desktop run follows
// desktop-runs, which apid hides while its flag or FAAS_SANDBOX_DESKTOP_RUNS
// is off; reading and cancelling a run stay, as do the other desktop tools.
func TestDesktopRunToolsFollowTheirCapability(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plan":"pro","capabilities":[],"hidden_capabilities":["desktop-runs","browser-runs"]}`))
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}, HideUnavailableCapabilities: true}, "2026-07-28")
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := toolNamesOf(catalog.Tools)
	for _, tool := range slices.Concat([]string{desktopRunStartTool, browserRunStartTool}, browserBatchTools, desktopBatchTools) {
		if slices.Contains(names, tool) {
			t.Errorf("%s listed while its capability is hidden", tool)
		}
	}
	for _, tool := range []string{desktopRunGetTool, desktopRunCancelTool, "gregale_create_sandbox"} {
		if !slices.Contains(names, tool) {
			t.Errorf("%s hidden with desktop-runs", tool)
		}
	}
}
