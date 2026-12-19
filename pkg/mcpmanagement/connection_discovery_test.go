package mcpmanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCompactConnectionContext(t *testing.T) {
	registry := api.CapabilitiesResponse{Plan: "pro", RegistryVersion: 3, ConditionalParking: true}
	apps := map[string]string{}
	for i := range 200 {
		apps[fmt.Sprintf("checkout-%d", i)] = fmt.Sprintf("id-%d", i)
		registry.Capabilities = append(registry.Capabilities, api.CapabilityStatus{Key: fmt.Sprintf("feature-%d", i), Enabled: i%2 == 0})
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(registry)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer backend.Close()
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			opts := Options{APIBase: backend.URL, Version: "test-version", Token: testToken, AllowedApps: apps,
				AllowWrites: true, Environments: &EnvironmentConsent{RequestReadApps: apps}}
			cs, ctx := connectSelectedTestServer(t, backend, opts, version)
			full := callTool(t, ctx, cs, "gregale_context", noArgs{}, false)
			if len(decodeField[map[string]string](t, full, "allowed_apps")) != len(apps) ||
				len(decodeField[capabilitySummary](t, full, "capabilities").Enabled) != 100 || full["workflow_tools"] != nil || full["workflow_next"] != nil {
				t.Fatal("default context lost the original grant or registry")
			}
			compact := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
			raw, _ := json.Marshal(compact)
			before, _ := json.Marshal(full)
			t.Logf("context bytes full=%d compact=%d", len(before), len(raw))
			if len(raw) >= 2000 || strings.Contains(string(raw), "checkout-") || strings.Contains(string(raw), "feature-") ||
				string(compact["account"]) != string(full["account"]) || string(compact["server_version"]) != `"test-version"` {
				t.Fatalf("compact context: %s", raw)
			}
			scope := decodeField[map[string]any](t, compact, "access")
			if scope["diagnostics"] != "selected_apps" || scope["diagnostic_app_count"] != float64(len(apps)) ||
				scope["app_restricted"] != true || scope["default_write"] != false {
				t.Fatalf("incorrect access summary: %v", scope)
			}
			tools := decodeField[map[string]string](t, compact, "workflow_tools")
			if tools["health"] != "gregale_get_health" || tools["capture_incident"] != "" || tools["upload"] != "" {
				t.Fatalf("incorrect entry points: %v", tools)
			}
			next := decodeField[map[string]workflowStep](t, compact, "workflow_next")
			if next["preflight"] != (workflowStep{Action: "select_toolset", Toolset: ToolsetRelease}) ||
				next["scan_incidents"] != (workflowStep{Action: "select_toolset", Toolset: ToolsetDiagnose, Fallback: tools["health"]}) {
				t.Fatalf("incorrect discovery guidance: %+v", next)
			}
		})
	}
}

// Use the same public catalog and native API handlers that back real incident
// scans. A context read must never perform a diagnostic read on its own.
func discoveryFixture(t *testing.T) (*incidentSignalsFixture, *httptest.Server) {
	t.Helper()
	f, signals := newIncidentSignalsFixture(t, false)
	f.mode.Store("both")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro", RegistryVersion: 3})
		default:
			signals.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return f, server
}

func TestAgentWorkflowCapabilityDiscovery(t *testing.T) {
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			f, b := discoveryFixture(t)
			opts := Options{APIBase: b.URL, Token: testToken}
			client, ctx := connectSelectedTestServer(t, b, opts, version)
			compact := contextArgs{Compact: true}
			core := callTool(t, ctx, client, "gregale_context", compact, false)
			next := decodeField[map[string]workflowStep](t, core, "workflow_next")
			tools := decodeField[map[string]string](t, core, "workflow_tools")
			catalog := listedTools(t, ctx, client)
			for task, name := range tools {
				if !catalog[name] || next[task].Action != "" {
					t.Fatalf("ambiguous or invisible entry %s=%s", task, name)
				}
			}
			if len(next) != 6 || tools["scan_incidents"] != "" || tools["image_review"] != "" ||
				next["scan_incidents"].Fallback != "gregale_get_health" || next["image_review"].Toolset != ToolsetRelease {
				t.Fatalf("unexpected core discovery: %v / %v", tools, next)
			}
			args := appArgs{App: "alpha"}
			health := callTool(t, ctx, client, next["scan_incidents"].Fallback, args, false)
			if health["triage"] == nil || f.reads.Load() != 0 {
				t.Fatal("fallback must provide health without scanning request data")
			}
			// Reconnect with the advertised catalog, retaining core. Follow the
			// scan's own pinned capture arguments without guessing an endpoint.
			opts.Toolsets = []string{ToolsetCore, next["scan_incidents"].Toolset, next["preflight"].Toolset}
			client, ctx = connectSelectedTestServer(t, b, opts, version)
			selected := callTool(t, ctx, client, "gregale_context", compact, false)
			tools = decodeField[map[string]string](t, selected, "workflow_tools")
			if tools["preflight"] != "gregale_preflight" || tools["image_review"] != "gregale_plan_deploy" ||
				tools["scan_incidents"] != scanIncidentSignalsTool || len(decodeField[map[string]workflowStep](t, selected, "workflow_next")) != 0 ||
				!decodeField[bool](t, selected, "read_only") || f.reads.Load() != 0 {
				t.Fatalf("wrong tool selection: %s", selected)
			}
			scan := callTool(t, ctx, client, tools["scan_incidents"], args, false)
			findings := decodeField[[]incidentSignal](t, scan, "findings")
			if len(findings) == 0 || findings[0].Capture == nil || findings[0].Capture.Tool != tools["capture_incident"] {
				t.Fatalf("unusable continuation: %s", scan)
			}
			bundle := callTool(t, ctx, client, tools["capture_incident"], findings[0].Capture.Arguments, false)
			if bundle["verification_baseline"] == nil || f.captures.Load() != 1 {
				t.Fatalf("expected one pinned capture: %s", bundle)
			}
		})
	}
}

func TestAgentWorkflowDeferredDiscovery(t *testing.T) {
	_, b := discoveryFixture(t)
	opts := Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetAll}, MaxListedTools: 48}
	sessions, ctx := connectSessions(t, b, opts, 2, nil)
	first, second := sessions[0], sessions[1]
	before := listedNames(t, ctx, first)
	compact := contextArgs{Compact: true}
	info := callTool(t, ctx, first, "gregale_context", compact, false)
	tools := decodeField[map[string]string](t, info, "workflow_tools")
	next := decodeField[map[string]workflowStep](t, info, "workflow_next")
	step := next["preflight"]
	if tools["find"] != findToolsName || tools["preflight"] != "" || step != (workflowStep{Action: "find_tool", Query: "gregale_preflight"}) ||
		!slices.Equal(before, listedNames(t, ctx, first)) {
		t.Fatalf("expected side-effect free discovery: %s", info)
	}
	callTool(t, ctx, first, tools["find"], findToolsArgs{Query: step.Query, Limit: 1}, false)
	after := callTool(t, ctx, first, "gregale_context", compact, false)
	other := callTool(t, ctx, second, "gregale_context", compact, false)
	if decodeField[map[string]string](t, after, "workflow_tools")["preflight"] != step.Query ||
		decodeField[map[string]workflowStep](t, after, "workflow_next")["preflight"].Action != "" ||
		decodeField[map[string]workflowStep](t, other, "workflow_next")["preflight"] != step {
		t.Fatal("search did not update only the requesting session")
	}
}

func TestAgentWorkflowDiscoveryLimits(t *testing.T) {
	f, b := discoveryFixture(t)
	opts := Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetCore, ToolsetDiagnose}, Environments: &EnvironmentConsent{}}
	cs, ctx := connectSelectedTestServer(t, b, opts, "2026-07-28")
	info := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
	tools := decodeField[map[string]string](t, info, "workflow_tools")
	next := decodeField[map[string]workflowStep](t, info, "workflow_next")
	if tools["scan_incidents"] != "" || tools["request_evidence"] != "" || next["scan_incidents"].Action != "review_diagnostic_consent" ||
		next["request_evidence"].Action != "review_diagnostic_consent" || next["scan_incidents"].Fallback != "gregale_get_health" || f.reads.Load() != 0 {
		t.Fatalf("missing diagnostic consent was ignored: %s", info)
	}

	// An agent key can narrow its operator's maximum on each request.
	opts.Environments, opts.agentKey, opts.agentKeyToolsetSelection = nil, true, true
	_, m, err := newManagementServer(api.NewClient(b.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	core := context.WithValue(t.Context(), agentKeyToolsetsContextKey{}, []string{ToolsetCore})
	tools, next = m.workflowTools(core)
	if tools["scan_incidents"] != "" || next["scan_incidents"].Toolset != ToolsetDiagnose || next["preflight"].Action != "" {
		t.Fatalf("offered catalog outside server maximum: %v / %v", tools, next)
	}
	selected := context.WithValue(t.Context(), agentKeyToolsetsContextKey{}, opts.Toolsets)
	tools, next = m.workflowTools(selected)
	if tools["scan_incidents"] != scanIncidentSignalsTool || next["scan_incidents"].Action != "" {
		t.Fatalf("stale agent-key selection: %v / %v", tools, next)
	}
}

func TestExactToolDocsMatchCoreCatalog(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		t.Run(fmt.Sprintf("hosted=%t", hosted), func(t *testing.T) {
			checkCoreReferences(t, hosted)
		})
	}
}

func checkCoreReferences(t *testing.T, hosted bool) {
	t.Helper()
	site := newDocsSite(t)
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	opts := catalogOptions(t, backend.URL, []string{ToolsetCore}, hosted)
	opts.docs = newDocsLibrary(site.URL, site.Client())
	cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	names := listedNames(t, ctx, cs)
	if hosted {
		listed := listedTools(t, ctx, cs)
		if !listed["gregale_plan_upload_deploy"] || !listed[continueFirstDeployTool] {
			t.Fatal("hosted core must list the first-deploy workflow")
		}
	}
	for _, name := range names {
		result := callTool(t, ctx, cs, "gregale_search_docs", docsSearchArgs{Query: name, Limit: 1}, false)
		hits := decodeField[[]docsHit](t, result, "results")
		if len(hits) != 1 || hits[0].Page != toolDocsPrefix+name || !strings.Contains(hits[0].Snippet, name) || hits[0].URL != "" {
			t.Fatalf("wrong match for %s: %+v", name, hits)
		}
		page := callTool(t, ctx, cs, "gregale_get_docs_page", docsPageArgs{Page: hits[0].Page}, false)
		body := decodeField[string](t, page, "markdown")
		if !strings.Contains(body, name) || !strings.Contains(body, "Input schema") || page["truncated"] != nil {
			t.Fatalf("incomplete reference for %s", name)
		}
		if name == "gregale_get_health" && (!strings.Contains(body, `"routes"`) || !strings.Contains(body, "serving_deployment_ids")) {
			t.Fatalf("missing health fields: %s", body)
		}
		if name == "gregale_plan_upload_deploy" && !strings.Contains(body, `"first_deploy"`) {
			t.Fatal("missing first_deploy input in the hosted reference")
		}
	}
	t.Logf("exact references: %d tools", len(names))
	if len(names) == 0 || site.fetches.Load() != 0 {
		t.Fatalf("names=%d external index fetches=%d", len(names), site.fetches.Load())
	}
}
