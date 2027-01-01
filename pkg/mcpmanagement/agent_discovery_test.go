package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

type discoveryRankingCase struct{ query, want string }

func TestAgentWorkflowDiscoveryRanking(t *testing.T) {
	checkDiscoveryRanking(t, []discoveryRankingCase{
		{"Which routes are returning 500s?", scanIncidentSignalsTool},
		{"diagnose 5xx on POST /checkout", "gregale_get_scoped_incident_bundle"},
		{"why is GET /catalog slow?", "gregale_get_scoped_incident_bundle"},
		{"did the fix work after rollback?", "gregale_verify_incident_recovery"},
		{"compare releases", releaseDiffTool},
		{"is this database migration safe to release?", migrationCheckTool},
		{"which pages look different after the release?", visualCheckTool},
		{"release notes", releaseNotesTool},
		{"how often do releases fail?", releaseReportTool},
		{"is my image ready to deploy?", "gregale_preflight"},
		{"follow rollout progress", "gregale_watch_rollout"},
		{"show PostgreSQL tables and columns", "gregale_get_postgres_schema"},
		{"why did my pg database wake up?", "gregale_get_postgres_activity"},
		{"filter logs by severity", "gregale_search_logs"},
		{"error budget burn", "gregale_get_slo_status"},
		{"where are my dead-letter messages?", "gregale_list_dead_letters"},
		{"queue backlog", "gregale_get_queue_state"},
		{"scheduled cron jobs", "gregale_list_crons"},
		{"list feature flags", "gregale_list_flags"},
		{"which downstream dependency is slow?", "gregale_get_dependency_latency"},
		{"inspect cold start history", "gregale_get_wake_history"},
		{"show me app health", "gregale_get_health"},
		{"review memory scaling", "gregale_plan_scale"},
		{"GREGaLE_get_route_budgets", "gregale_get_route_budgets"},
	})
}

// Keep the common read paths findable as their tool and field guidance
// gets shorter. Each search runs in a fresh local and hosted session.
func TestAgentWorkflowDiscoveryCore(t *testing.T) {
	checkDiscoveryRanking(t, []discoveryRankingCase{
		{"find deployment history for a commit SHA", "gregale_list_app_deployments"},
		{"list failed production deployments for an app", "gregale_list_app_deployments"},
		{"build logs for a release", getReleaseBuildLogsTool},
		{"check a GitHub push release", getGitHubPushReleaseTool},
		{"list error groups by fingerprint", "gregale_list_error_groups"},
		{"check an action outcome after a lost reply", "gregale_get_action_outcome"},
	})
}

// Similar terms can refer to individual events, aggregate counts, delivery
// health or destination settings. Exercise both catalog configurations.
func TestAgentWorkflowDiscoveryPrecision(t *testing.T) {
	checkDiscoveryRanking(t, []discoveryRankingCase{
		{"log delivery volume and dropped counts", "gregale_get_log_drain_health"},
		{"external log collector delivery errors", "gregale_get_log_drain_health"},
		{"logs sent to a collector: failed and dropped", "gregale_get_log_drain_health"},
		{"delivered dropped logs last error", "gregale_get_log_drain_health"},
		{"log drain volume summary and delivery failures", "gregale_get_log_drain_health"},
		{"check delivery health of one log drain", "gregale_get_log_drain_health"},
		{"how many logs reached the external collector?", "gregale_get_log_drain_health"},
		{"log forwarding failures to external destination", "gregale_get_log_drain_health"},
		{"drain delivered dropped counts and last error", "gregale_get_log_drain_health"},
		{"why did my log drain stop delivering?", "gregale_get_log_drain_health"},
		{"which log drains are enabled?", "gregale_list_log_drains"},
		{"list log destinations and their hosts", "gregale_list_log_drains"},
		{"configured log collectors by destination", "gregale_list_log_drains"},
		{"log drain IDs and kind", "gregale_list_log_drains"},
		{"which external host receives app logs?", "gregale_list_log_drains"},
		{"log counts by level", "gregale_get_log_facets"},
		{"log breakdown by source and busiest route", "gregale_get_log_facets"},
		{"aggregate log volume", "gregale_get_log_facets"},
		{"log volume by severity and status class", "gregale_get_log_facets"},
		{"error log counts by source", "gregale_get_log_facets"},
		{"how many messages by severity and route?", "gregale_get_log_facets"},
		{"log volume summary by level for failed requests", "gregale_get_log_facets"},
		{"filter logs by severity", "gregale_search_logs"},
		{"search logs for trace text", "gregale_search_logs"},
		{"filter individual log messages by level", "gregale_search_logs"},
		{"find logs for a request ID", "gregale_search_logs"},
		{"search log messages for delivery errors", "gregale_search_logs"},
		{"filter logs for dropped messages by trace", "gregale_search_logs"},
		{"list alert notification channels", "gregale_list_notification_channels"},
		{"last delivery error for a notification channel", "gregale_list_notification_channels"},
		{"alert webhook destination host and last delivery", "gregale_list_notification_channels"},
		{"app health and serving releases", "gregale_get_health"},
		{"show app logs from a parked app archive", "gregale_get_logs"},
		{"read archived logs for a parked app", "gregale_get_logs"},
	})
}

// Use real published schemas and independent sessions so each query pays
// exactly the context cost of discovering its own tools.
func checkDiscoveryRanking(t *testing.T, tasks []discoveryRankingCase) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("tool search contacted the backend: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	for _, hosted := range []bool{false, true} {
		opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, hosted)
		opts.MaxListedTools = DefaultMaxListedTools
		if opts.Environments != nil {
			opts.Environments.RequestReadApps = map[string]string{"alpha": "app-one"}
			opts.Capabilities = append(opts.Capabilities, api.ScopeDataRead)
		}
		s, _, err := newManagementServer(api.NewClient(backend.URL, testToken), opts)
		if err != nil {
			t.Fatal(err)
		}
		for i, tc := range tasks {
			t.Run(fmt.Sprintf("hosted=%v/%02d", hosted, i+1), func(t *testing.T) {
				cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
				list := func() ([]string, int) {
					page, err := cs.ListTools(ctx, nil)
					if err != nil || page.NextCursor != "" {
						t.Fatalf("catalog: %v", err)
					}
					return toolNamesOf(page.Tools), len(mustJSON(t, page.Tools))
				}
				search := func() ([]foundTool, int) {
					result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: findToolsName, Arguments: map[string]any{"query": tc.query}})
					if err != nil || result.IsError {
						t.Fatalf("search: %v", err)
					}
					var answer findToolsResult
					if err := json.Unmarshal(mustJSON(t, result.StructuredContent), &answer); err != nil {
						t.Fatal(err)
					}
					return answer.Tools, len(mustJSON(t, result))
				}
				before, initialBytes := list()
				for _, limit := range []int{0, 1, maxFoundTools} {
					raw := callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: tc.query, Preview: true, Limit: limit}, false)
					tools := decodeField[[]foundTool](t, raw, "tools")
					if len(tools) == 0 || tools[0].Name != tc.want || limit == 1 && len(tools) != 1 || string(raw["added"]) != "0" {
						t.Errorf("preview %q limit=%d: expected %s first without loading schemas, got %v", tc.query, limit, tc.want, tools)
					}
				}
				if previewed, _ := list(); !slices.Equal(before, previewed) {
					t.Fatal("preview changed the listed tools")
				}
				got, replyBytes := search()
				after, listedBytes := list()
				again, _ := search()
				repeated, _ := list()
				first := ""
				if len(got) > 0 {
					first = got[0].Name
				}
				stable := slices.Equal(after, repeated) && len(again) > 0 && again[0].Name == first
				t.Logf("discovery %s", mustJSON(t, map[string]any{"hosted": hosted, "query": tc.query, "want": tc.want, "first": first, "results": len(got), "added": len(after) - len(before), "initial_bytes": initialBytes, "added_bytes": listedBytes - initialBytes, "reply_bytes": replyBytes, "repeat_stable": stable}))
				if first != tc.want || !slices.Contains(after, tc.want) || !stable || len(got) > 3 || len(after) > DefaultMaxListedTools {
					t.Errorf("query %q got %q, want %q first, stable=%v", tc.query, first, tc.want, stable)
				}
				if listedBytes-initialBytes > 16<<10 || replyBytes > 2<<10 {
					t.Errorf("query %q loaded %d schema bytes and %d reply bytes", tc.query, listedBytes-initialBytes, replyBytes)
				}
			})
		}
	}
}

func TestAgentWorkflowDiscoveryPreview(t *testing.T) {
	const cap = 16 // Two discovery slots.
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetAll}, AllowWrites: true, MaxListedTools: cap}
	sessions, ctx := connectSessions(t, backend, opts, 2, nil)
	cs := sessions[0]
	search := func(query string, limit int, preview bool) findToolsResult {
		t.Helper()
		raw := callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: query, Limit: limit, Preview: preview}, false)
		var out findToolsResult
		if err := json.Unmarshal(mustJSON(t, raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	initial := listedNames(t, ctx, cs)
	if len(initial) != cap-2 {
		t.Fatalf("unexpected pinned tools %v", initial)
	}
	preview := search("postgres", 99, true)
	if len(preview.Tools) <= 2 || len(preview.Tools) > maxFoundTools || preview.Added != 0 || len(preview.Removed) != 0 ||
		!slices.Equal(initial, listedNames(t, ctx, cs)) {
		t.Fatalf("preview changed listing: %+v", preview)
	}
	for _, tc := range []struct{ query, want string }{
		{"PG schema", "gregale_get_postgres_schema"},
		{"DLQ", "gregale_list_dead_letters"},
		{"config history", "gregale_list_config_history"},
		{"DELETE /v1/flags/apply", "gregale_get_scoped_incident_bundle"},
		{"CPU and RAM", "gregale_plan_scale"},
		{"  `GREGaLE_get_HEALTH` ", "gregale_get_health"},
	} {
		out := search(tc.query, 1, true)
		if len(out.Tools) != 1 || out.Tools[0].Name != tc.want || !out.Tools[0].ReadOnly || out.Added != 0 || out.Remaining != preview.Remaining {
			t.Fatalf("wrong preview for %q: %+v", tc.query, out)
		}
	}
	for _, prefix := range []string{"gregale_appl", "gregale_dele"} {
		out := search(prefix, 20, true)
		if !slices.ContainsFunc(out.Tools, func(tool foundTool) bool {
			return !tool.ReadOnly && strings.HasPrefix(tool.Name, prefix)
		}) || out.Added != 0 {
			t.Fatalf("missing write prefix %q: %+v", prefix, out)
		}
	}
	write := search("gregale_apply_deploy", 1, true)
	if len(write.Tools) != 1 || write.Tools[0].ReadOnly || write.Tools[0].Listed || !slices.Equal(initial, listedNames(t, ctx, cs)) {
		t.Fatalf("incorrect write preview %+v", write)
	}
	first, second := preview.Tools[0].Name, preview.Tools[1].Name
	const other = "gregale_get_scoped_incident_bundle"
	if result := search(first, 0, false); result.Added != 1 || len(result.Tools) != 1 || !result.Tools[0].Listed {
		t.Fatalf("failed exact add %+v", result)
	}
	search(other, 0, false)
	full := listedNames(t, ctx, cs)
	out := search("postgres", 2, true)
	if !slices.Equal(full, listedNames(t, ctx, cs)) || len(out.Tools) != 2 || !out.Tools[0].Listed || out.Tools[1].Listed || len(out.Removed) != 0 || out.Added != 0 {
		t.Fatalf("preview disturbed full catalog %+v", out)
	}
	out = search("postgres", 2, false)
	after := listedNames(t, ctx, cs)
	if len(after) != cap || !slices.Contains(after, first) || !slices.Contains(after, second) || !slices.Equal(out.Removed, []string{other}) ||
		out.Added != 1 || out.Remaining != preview.Remaining-2 {
		t.Fatalf("evicted an active match: %+v", out)
	}
	out = search("postgres postgres", 2, false)
	if out.Added != 0 || len(out.Removed) != 0 || !slices.Equal(after, listedNames(t, ctx, cs)) ||
		!slices.Equal(initial, listedNames(t, ctx, sessions[1])) {
		t.Fatalf("repeated query changed the catalog: %+v", out)
	}
}

func TestAgentWorkflowDiscoveryVisibility(t *testing.T) {
	var enabled atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			t.Errorf("unexpected lookup: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if !enabled.Load() {
			_, _ = w.Write([]byte(`{"hidden_capabilities":["log-search"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"plan":"pro"}`))
	}))
	defer backend.Close()
	opts := Options{
		APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetAll}, MaxListedTools: 1,
		HideUnavailableCapabilities: true, Environments: &EnvironmentConsent{},
		Capabilities: []string{api.ScopeManagedPostgresRead}, // No data:read or writes.
	}
	sessions, ctx := connectSessions(t, backend, opts, 1, func(m *management) { m.catalog.refreshEvery = 0 })
	cs := sessions[0]
	for _, on := range []bool{false, true, false} {
		enabled.Store(on)
		if got := listedNames(t, ctx, cs); !slices.Equal(got, []string{findToolsName}) {
			t.Fatalf("single slot listing %v", got)
		}
		for _, preview := range []bool{true, false} {
			for _, q := range []string{"gregale_search_logs", "gregale_get_log_facets", "gregale_apply_deploy", "gregale_appl", "gregale_get_postgres_schema", "show PostgreSQL tables and columns"} {
				raw := callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: q, Preview: preview}, false)
				tools := decodeField[[]foundTool](t, raw, "tools")
				want := on && (q == "gregale_search_logs" || q == "gregale_get_log_facets")
				if (len(tools) > 0) != want || want && (tools[0].Name != q || tools[0].Listed) || string(raw["added"]) != "0" {
					t.Fatalf("wrong visibility enabled=%t preview=%t %s", on, preview, raw["tools"])
				}
			}
		}
	}
}
