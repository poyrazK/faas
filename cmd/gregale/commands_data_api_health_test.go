package main_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func dataAPIHealthFixture(ready bool, refresh string, active int) string {
	database, sql := "reachable", "ready"
	capacity := 2
	if refresh != "disabled" {
		capacity = 1
	}
	if !ready {
		sql = "unready"
		if refresh != "active" && refresh != "paused" {
			database = "unknown"
		}
	}
	return fmt.Sprintf(`{"version":1,"live":true,"ready":%t,"checks":{"engine":"reachable","sql":%q,"database":%q,"refresh":%q},"admission":{"active":%d,"queued":0,"capacity":%d,"queue_capacity":8},"pool":%s,"private":"private-response-secret"}`, ready, sql, database, refresh, active, capacity, dataAPIHealthPoolFixture(capacity))
}

func dataAPIHealthPoolFixture(capacity int) string {
	return fmt.Sprintf(`{"state":"observed","checked_at":"2026-10-16T10:00:00Z","capacity":%d,"available":0,"waiting":0,"timeouts_total":0,"private":"private-response-secret"}`, capacity)
}

func TestDataAPIHealthReportSeparatesCurrentChecksAndRecentFailures(t *testing.T) {
	for _, scenario := range []string{"healthy", "saturated", "paused", "unready", "engine-exit", "legacy", "edge-health", "redirect", "partial-logs", "logs-unavailable", "deadline", "pool-waiting", "pool-waiting-idle", "pool-timeouts", "pool-missing", "pool-invalid", "pool-unknown", "budget-unknown", "budget-exceeded", "database-timings", "batching-on", "batching-direct", "batching-invalid"} {
		t.Run(scenario, func(t *testing.T) {
			var redirected, reads atomic.Int32
			target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
			defer target.Close()
			serving := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Cache-Control") != "no-cache" {
					t.Error("health probes must be read-only and carry no credentials")
				}
				if scenario == "redirect" {
					http.Redirect(w, r, target.URL, http.StatusFound)
					return
				}
				if r.URL.Path == "/livez" {
					if scenario == "legacy" {
						http.NotFound(w, r)
						return
					}
					_, _ = fmt.Fprint(w, `{"version":1,"live":true,"private":"private-response-secret"}`)
					return
				}
				legacy := scenario == "legacy" || scenario == "edge-health"
				if r.URL.Path == api.DataAPIReadinessPath && legacy {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path == "/healthz" && scenario == "edge-health" {
					w.Header().Set("X-Faas-Health-Source", "edge")
					_, _ = fmt.Fprint(w, `{"status":"ok","source":"edge"}`)
					return
				}
				if r.URL.Path != api.DataAPIReadinessPath && !(legacy && r.URL.Path == "/healthz") {
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
				ready, refresh, active := true, "disabled", 0
				switch scenario {
				case "legacy":
					_, _ = fmt.Fprint(w, `{"ready":true}`)
					return
				case "saturated":
					ready, active = false, 2
				case "paused":
					refresh = "paused"
				case "unready", "engine-exit":
					ready = false
				}
				if !ready {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				body := dataAPIHealthFixture(ready, refresh, active)
				switch scenario {
				case "pool-waiting":
					// Beyond the probe's own query; no request needs to be in
					// flight, since background pool users wait too.
					body = strings.ReplaceAll(body, `"waiting":0`, `"waiting":2`)
				case "pool-waiting-idle":
					// The one waiter is PostgREST's own metrics query.
					body = strings.ReplaceAll(body, `"waiting":0`, `"waiting":1`)
				case "pool-timeouts":
					body = strings.ReplaceAll(body, `"timeouts_total":0`, `"timeouts_total":9`)
				case "pool-missing":
					body = strings.ReplaceAll(body, `,"pool":`+dataAPIHealthPoolFixture(api.DataAPIDefaultPoolConnections), ``)
				case "pool-invalid":
					body = strings.ReplaceAll(body, `"waiting":0`, `"waiting":"private-response-secret"`)
				case "pool-unknown":
					body = strings.ReplaceAll(body, dataAPIHealthPoolFixture(api.DataAPIDefaultPoolConnections), `{"state":"unknown","reason":"timeout","checked_at":"2026-10-16T10:00:00Z"}`)
				case "batching-on":
					body = strings.ReplaceAll(body, `,"private":`, `,"engine_batching":{"state":"on","transactions":12,"background_ends":9,"background_end_errors":1,"passed_through":3},"private":`)
				case "batching-direct":
					body = strings.ReplaceAll(body, `,"private":`, `,"engine_batching":{"state":"direct","reason":"unsupported_connection"},"private":`)
				case "batching-invalid":
					body = strings.ReplaceAll(body, `,"private":`, `,"engine_batching":{"state":"on","transactions":"private-response-secret"},"private":`)
				}
				if scenario == "engine-exit" {
					body = strings.ReplaceAll(strings.ReplaceAll(body, `"engine":"reachable"`, `"engine":"unreachable"`), `"sql":"unready"`, `"sql":"unknown"`)
				}
				_, _ = fmt.Fprint(w, body)
			}))
			defer serving.Close()
			original := http.DefaultTransport
			http.DefaultTransport = serving.Client().Transport
			defer func() { http.DefaultTransport = original }()
			management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer owner-test-token" {
					t.Error("only authorized management reads are permitted")
				}
				switch r.URL.Path {
				case "/v1/apps/notes/data-api/connection-budget":
					if scenario == "budget-unknown" || scenario == "budget-exceeded" {
						value := connectionBudgetFixture()
						if scenario == "budget-unknown" {
							value.State = "unknown"
							value.Databases[0].State = "unknown"
							value.Databases[0].Capacity = api.ConnectionBudgetCapacity{State: "unknown"}
							value.Databases[0].Reasons = []string{"capacity_unverified"}
						} else {
							value.State = "over_budget"
							value.Databases[0].State = "over_budget"
							*value.Databases[0].Capacity.UsableConnections = 6
						}
						main.WriteJSONTest(w, value)
						return
					}
					main.WriteJSONTest(w, api.DataAPIConnectionBudgets{Version: 1, App: "notes", State: "not_applicable", Databases: []api.ManagedPostgresConnectionBudget{}})
				case "/v1/apps/notes":
					main.WriteJSONTest(w, api.AppResponse{Slug: "notes", CanonicalURL: serving.URL})
				case "/v1/apps/notes/data-api/status", "/v1/apps/notes/data-api/runtime":
					// An older control plane: the runtime comparison is unknown
					// and adds no finding (data_api_runtime_ext_test.go covers it).
					api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "not_found", "Not found", "no such API route"))
				case "/v1/apps/notes/logs":
					if scenario == "logs-unavailable" {
						http.Error(w, "private-stream-secret", http.StatusForbidden)
						return
					}
					if scenario == "deadline" {
						<-r.Context().Done()
						return
					}
					if r.URL.Query().Get("follow") == "true" || r.URL.Query().Get("since") == "" {
						t.Error("health must use a bounded recent sample")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if scenario == "partial-logs" {
						_, _ = fmt.Fprint(w, "event: degraded\ndata: {\"private\":\"private-stream-secret\"}\n\n")
						return
					}
					if scenario == "database-timings" {
						for _, line := range []string{databaseTimingFixture(t, 1, 250, "observed", false), databaseTimingFixture(t, 2, 1000, "missing_header", false), dataAPIDiagnosticFixture(t, 3, "rest", "completed", 200, 1, nil)} {
							line = strings.ReplaceAll(line, "2026-10-11T10:00:00Z", time.Now().UTC().Format(time.RFC3339Nano))
							_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", dataAPIDiagnosticEnvelope(t, line))
						}
						_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
						return
					}
					for i, code := range []string{"data_api_overloaded", "query_timeout", "data_api_refresh_paused", "data_api_refresh_unavailable", "response_too_large", "data_api_rate_limited", "data_api_concurrency_limited"} {
						outcome := "unavailable"
						if i == 0 {
							outcome = "overloaded"
						}
						if i == 1 {
							outcome = "query_timeout"
						}
						if i == 2 {
							outcome = "rejected"
						}
						line := dataAPIDiagnosticFixture(t, i+1, "rest", outcome, 503, 10, code)
						if code == "response_too_large" {
							metadata := fmt.Sprintf(`{"source":"content_length","limit_bytes":%d,"observed_at_least_bytes":%d}`, api.DataAPIMaxResponseBytes, api.DataAPIMaxResponseBytes+1)
							line = responseLimitDiagnosticFixture(t, i+1, metadata, false)
						}
						if code == "data_api_rate_limited" {
							line = rateLimitDiagnosticFixture(t, i+1, `{"reason":"subject","per_second":10,"burst":20,"retry_after_seconds":1}`)
						}
						if code == "data_api_concurrency_limited" {
							line = concurrencyLimitDiagnosticFixture(t, i+1, `{"reason":"subject","max_concurrent":1,"active":0,"cooling_down":1,"retry_after_seconds":15}`)
						}
						line = strings.ReplaceAll(line, "2026-10-11T10:00:00Z", time.Now().UTC().Format(time.RFC3339Nano))
						_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", dataAPIDiagnosticEnvelope(t, line))
					}
					_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
				default:
					t.Errorf("unexpected management path %s", r.URL.Path)
				}
			}))
			defer management.Close()
			t.Setenv("FAAS_API", management.URL)
			t.Setenv("FAAS_TOKEN", "owner-test-token")
			stdout, stderr, restore := main.SwapIO(t)
			defer restore()
			args := []string{"--json", "data-api", "health", "notes", "--since", "15m"}
			if scenario == "deadline" {
				args = append(args, "--timeout", "250ms")
			}
			code := main.Run(args)
			var report main.DataAPIHealthReport
			if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
				t.Fatalf("report: %v, stdout=%s stderr=%s", err, stdout.String(), stderr())
			}
			wantReads := int32(2)
			if scenario == "legacy" || scenario == "edge-health" {
				wantReads++
			}
			if (code == 0) != (scenario == "healthy" || strings.HasPrefix(scenario, "batching-") || scenario == "pool-timeouts" || scenario == "pool-waiting-idle" || scenario == "budget-unknown" || scenario == "database-timings" || scenario == "partial-logs" || scenario == "logs-unavailable" || scenario == "deadline") || reads.Load() != wantReads || redirected.Load() != 0 {
				t.Fatalf("exit=%d reads=%d redirects=%d report=%+v", code, reads.Load(), redirected.Load(), report)
			}
			if scenario == "edge-health" && (report.Status != "unknown" || !slices.Contains(report.PartialReasons, "readiness_edge_answered")) {
				t.Fatalf("synthetic response qualified as readiness: %+v", report)
			}
			if scenario == "database-timings" {
				timings := report.Diagnostics.DataRequests.DatabaseTimings
				if report.Partial || report.Status != "healthy" || timings.ObservedRequests != 1 || timings.UnknownRequests != 1 || timings.WithoutTimings != 1 || *timings.ByPhase["transaction"].LatencyMS.P95 != 250 {
					t.Fatalf("database timing coverage changed current readiness: %+v", report)
				}
			}
			if scenario == "healthy" && (report.Status != "healthy" || len(report.RecentFindings) != 8 || report.Diagnostics.Failures.RefreshPaused != 1 || report.Diagnostics.Failures.RefreshUnavailable != 1 || report.Diagnostics.Failures.ResponseTooLarge != 1 || report.Diagnostics.Failures.RateLimited != 1 || report.Diagnostics.Failures.ConcurrencyLimited != 1 || !slices.Contains(report.RecentFindings, "response_limits_observed") || !slices.Contains(report.RecentFindings, "rate_limits_observed") || !slices.Contains(report.RecentFindings, "user_concurrency_limits_observed")) {
				t.Fatalf("recent evidence changed current health: %+v", report)
			}
			if scenario == "budget-unknown" && (report.Status != "healthy" || !report.Partial || report.ConnectionBudget == nil || report.ConnectionBudget.State != "unknown") {
				t.Fatal("unknown budget changed valid SQL readiness", report)
			}
			if scenario == "budget-exceeded" && (report.Status != "degraded" || !slices.Contains(report.CurrentFindings, "connection_budget_exceeded") || report.Readiness.Ready == nil || !*report.Readiness.Ready) {
				t.Fatal("budget comparison discarded SQL readiness", report)
			}
			for scenarioName, finding := range map[string]string{"saturated": "admission_saturated", "paused": "refresh_paused", "unready": "database_connectivity_unknown", "engine-exit": "engine_unreachable"} {
				if scenario == scenarioName && !slices.Contains(report.CurrentFindings, finding) {
					t.Fatalf("missing %s: %+v", finding, report)
				}
			}
			if (scenario == "legacy" || scenario == "redirect" || scenario == "partial-logs" || scenario == "logs-unavailable" || scenario == "deadline") && !report.Partial {
				t.Fatal("missing coverage must stay partial")
			}
			if (scenario == "partial-logs" || scenario == "logs-unavailable" || scenario == "deadline") && (report.Status != "healthy" || !slices.Contains(report.PartialReasons, "recent_diagnostics_partial")) {
				t.Fatalf("a partial log sample must stay listed beside healthy current readiness: %+v", report)
			}
			// Engine batching is reported, never a finding (ADR-20261220183129).
			if batching := report.Readiness.EngineBatching; strings.HasPrefix(scenario, "batching-") {
				want := map[string]string{"batching-on": "on", "batching-direct": "direct", "batching-invalid": "invalid"}[scenario]
				if batching == nil || batching.State != want || report.Status != "healthy" {
					t.Fatalf("engine batching = %+v in %+v, want %s", batching, report, want)
				}
				if scenario == "batching-on" && (*batching.Transactions != 12 || *batching.BackgroundEndErrors != 1) {
					t.Fatalf("engine batching counts = %+v", batching)
				}
			} else if batching != nil && scenario != "edge-health" {
				t.Fatalf("a runtime without the report gained one: %+v", batching)
			}
			if strings.HasPrefix(scenario, "pool-") {
				if report.Readiness.State != "ok" || report.Readiness.Ready == nil || !*report.Readiness.Ready {
					t.Fatal("pool diagnostics discarded valid readiness")
				}
				partial := scenario == "pool-missing" || scenario == "pool-invalid" || scenario == "pool-unknown"
				if report.Partial != partial || slices.Contains(report.CurrentFindings, "pool_waiting") != (scenario == "pool-waiting") {
					t.Fatalf("pool evidence changed health incorrectly: %+v", report)
				}
				if scenario == "pool-timeouts" && (report.Status != "healthy" || *report.Readiness.Pool.TimeoutsTotal != 9) {
					t.Fatal("cumulative counter became a current failure")
				}
			}
			for _, secret := range []string{"private-response-secret", "private-stream-secret", "owner-test-token", "private-sentinel"} {
				if strings.Contains(stdout.String()+stderr(), secret) {
					t.Fatal("health leaked untrusted content")
				}
			}
		})
	}
}

func TestDataAPIHealthRejectsUnsafeAndInconsistentResponses(t *testing.T) {
	valid := dataAPIHealthFixture(true, "disabled", 0)
	for _, body := range []string{
		strings.ReplaceAll(valid, `"engine":"reachable"`, `"engine":"private-secret"`),
		strings.ReplaceAll(valid, `"ready":true`, `"ready":false`),
		strings.ReplaceAll(valid, `"database":"reachable"`, `"database":"unknown"`),
		strings.ReplaceAll(valid, `"active":0`, `"active":3`),
		// adr: 20261021180534 — pools take 1 to 8 connections.
		strings.ReplaceAll(valid, `"capacity":2`, `"capacity":9`),
		strings.ReplaceAll(valid, `"capacity":2`, `"capacity":0`),
		strings.ReplaceAll(valid, `"queued":0`, `"queued":9`),
		strings.ReplaceAll(valid, `"active":0,`, ``),
		valid + strings.Repeat(" ", api.DataAPIHealthMaxBytes),
		`private-upstream-error`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
		probe := main.ProbeDataAPIHealth(context.Background(), server.Client(), server.URL, false)
		server.Close()
		if probe.State != "invalid" || probe.Checks != nil || probe.Admission != nil {
			t.Fatalf("accepted unsafe response: %+v", probe)
		}
	}
}

func TestDataAPIHealthProbeDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if probe := main.ProbeDataAPIHealth(ctx, server.Client(), server.URL, false); probe.State != "unreachable" {
		t.Fatalf("deadline: %+v", probe)
	}
}
