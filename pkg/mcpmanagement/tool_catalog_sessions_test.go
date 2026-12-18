package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// connectSessions opens n client sessions on one management server, as a
// hosted grant's server serves several connections.
func connectSessions(t *testing.T, backend *httptest.Server, opts Options, n int, tune func(*management)) ([]*mcp.ClientSession, context.Context) {
	t.Helper()
	c := api.NewClient(backend.URL, testToken)
	c.SetCompletionCache(nil)
	s, m, err := newManagementServer(c, opts)
	if err != nil {
		t.Fatal(err)
	}
	if tune != nil {
		tune(m)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	var sessions []*mcp.ClientSession
	for range n {
		ct, st := mcp.NewInMemoryTransports()
		ss, err := s.Connect(ctx, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ss.Close() })
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "catalog-test", Version: "1"}, nil).Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		sessions = append(sessions, cs)
	}
	return sessions, ctx
}

func listedNames(t *testing.T, ctx context.Context, cs *mcp.ClientSession) []string {
	t.Helper()
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	return toolNamesOf(catalog.Tools)
}

// A found tool joins only the finding session's listing; another session on
// the same server keeps its own catalog, and a known name is still callable.
func TestFoundToolsBelongToTheirSession(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	sessions, ctx := connectSessions(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}, MaxListedTools: 48}, 2, nil)
	alice, bob := sessions[0], sessions[1]
	callTool(t, ctx, alice, findToolsName, map[string]any{"query": "postgres schema", "limit": 1}, false)
	if !slices.Contains(listedNames(t, ctx, alice), "gregale_get_postgres_schema") {
		t.Fatal("finding session does not list its found tool")
	}
	if slices.Contains(listedNames(t, ctx, bob), "gregale_get_postgres_schema") {
		t.Fatal("another session lists a tool it did not find")
	}
	// Unlisted is not unavailable: the backend 404s, the tool ran.
	callTool(t, ctx, bob, "gregale_get_postgres_schema", map[string]any{"app": "alpha", "database": "main"}, true)
}

func TestHostedCatalogReservesDiscoverySlots(t *testing.T) {
	const limit = 3
	f := newRemoteFixtureWithOptions(t, false, HTTPOptions{
		Hosted: true, Onboarding: "browser", Toolsets: []string{ToolsetCore}, MaxListedTools: limit,
	})
	connect := func() (*mcp.ClientSession, context.Context) {
		t.Helper()
		flow := f.begin(scopeRead)
		start := f.submitConsent(flow, url.Values{
			"request_id": {flow.requestID}, "csrf": {flow.csrf}, "decision": {"start-login"}, "toolsets": {ToolsetCore},
		}, f.server.URL)
		_ = start.Body.Close()
		if start.StatusCode != http.StatusSeeOther {
			t.Fatalf("native sign-in = %d", start.StatusCode)
		}
		approved := f.submitConsent(flow, url.Values{
			"request_id": {flow.requestID}, "csrf": {browserReviewCSRF(t, f, flow)}, "decision": {"approve"},
			"app_access": {"selected"}, "apps": {"alpha"}, "toolsets": {ToolsetCore},
		}, f.server.URL)
		_ = approved.Body.Close()
		callback, err := url.Parse(approved.Header.Get("Location"))
		if err != nil || approved.StatusCode != http.StatusSeeOther {
			t.Fatalf("grant approval = %d (%v)", approved.StatusCode, err)
		}
		var token tokenResponse
		decodeResponse(t, f.exchange(callback.Query().Get("code"), testVerifier, f.resource, f.clientID), &token) //nolint:bodyclose // decodeResponse closes the response body.
		return f.connect(token, "2026-07-28")
	}
	first, ctx := connect()
	second, otherCtx := connect()
	initial := listedNames(t, ctx, first)
	if len(initial) != 2 || !slices.Contains(initial, findToolsName) || !slices.Contains(initial, openReleaseTool) {
		t.Fatalf("initial catalog did not reserve a slot alongside release inspection and discovery: %v", initial)
	}

	search := func(query string) findToolsResult {
		t.Helper()
		fields := callTool(t, ctx, first, findToolsName, findToolsArgs{Query: query, Limit: 1}, false)
		var out findToolsResult
		if err := json.Unmarshal(mustJSON(t, fields), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	health := search("health")
	if len(health.Tools) != 1 || health.Tools[0].Name != "gregale_get_health" {
		t.Fatalf("could not discover app health: %+v", health)
	}
	healthTool := health.Tools[0].Name
	if listed := listedNames(t, ctx, first); len(listed) != limit || !slices.Contains(listed, healthTool) {
		t.Fatalf("discovered health tool missing from the capped catalog: %v", listed)
	}
	app := callTool(t, ctx, first, healthTool, map[string]string{"app": "alpha"}, false)
	if string(app["app_id"]) != `"alice-app"` {
		t.Fatalf("tool returned the wrong app: %s", app)
	}
	if listed := listedNames(t, otherCtx, second); !slices.Equal(listed, initial) {
		t.Fatalf("discovery changed another OAuth grant: %v", listed)
	}

	inventory := search("gregale_get_app")
	if len(inventory.Tools) != 1 || inventory.Tools[0].Name != "gregale_get_app" || !slices.Equal(inventory.Removed, []string{healthTool}) {
		t.Fatalf("search did not replace the oldest result: %+v", inventory)
	}
	if listed := listedNames(t, ctx, first); len(listed) != limit || slices.Contains(listed, healthTool) || !slices.Contains(listed, openReleaseTool) {
		t.Fatalf("eviction changed the pinned tools or exceeded the cap: %v", listed)
	}
	const unconsented = "gregale_get_postgres_schema"
	if out := search(unconsented); len(out.Tools) != 0 {
		t.Fatalf("search disclosed a tool outside the grant: %+v", out)
	}
	result, err := first.CallTool(ctx, &mcp.CallToolParams{Name: unconsented, Arguments: map[string]string{"app": "alpha"}})
	if err == nil && (result == nil || !result.IsError) {
		t.Fatal("discovery allowed a call outside the grant")
	}
}

// A capability released while a connection is open adds its tools on a later
// tools/list, and one withdrawn removes them.
func TestCapabilityChangesReachAnOpenConnection(t *testing.T) {
	var released atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if released.Load() {
			_, _ = w.Write([]byte(`{"plan":"pro","capabilities":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"plan":"pro","capabilities":[],"hidden_capabilities":["incidents"]}`))
	}))
	defer backend.Close()
	sessions, ctx := connectSessions(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetAll}, HideUnavailableCapabilities: true}, 1, func(m *management) { m.catalog.refreshEvery = 0 })
	cs := sessions[0]
	if slices.Contains(listedNames(t, ctx, cs), "gregale_list_incidents") {
		t.Fatal("hidden capability listed")
	}
	released.Store(true)
	if !slices.Contains(listedNames(t, ctx, cs), "gregale_list_incidents") {
		t.Fatal("released capability not listed")
	}
	ref := docsPageArgs{Page: toolDocsPrefix + "gregale_list_incidents"}
	callTool(t, ctx, cs, "gregale_get_docs_page", ref, false)
	released.Store(false)
	if slices.Contains(listedNames(t, ctx, cs), "gregale_list_incidents") {
		t.Fatal("withdrawn capability still listed")
	}
	callTool(t, ctx, cs, "gregale_get_docs_page", ref, true)
}
