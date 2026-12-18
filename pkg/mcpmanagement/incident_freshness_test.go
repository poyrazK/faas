package mcpmanagement

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIncidentFreshnessBoundary(t *testing.T) {
	end := time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)
	limit := api.AppHealthEvidenceMaxAge
	for _, tc := range []struct {
		elapsed time.Duration
		status  string
		left    int64
	}{
		{-1, "invalid", 0},
		{0, "current", int64(limit / time.Second)},
		{limit - 1500*time.Millisecond, "current", 1},
		{limit, "current", 0},
		{limit + time.Nanosecond, "expired", 0},
	} {
		got := incidentWindowFreshness(end, end.Add(tc.elapsed))
		if got.Status != tc.status || got.RemainingSeconds != tc.left || !got.FreshUntil.Equal(end.Add(limit)) {
			t.Fatalf("elapsed %s: %+v", tc.elapsed, got)
		}
	}
}

func TestIncidentFreshnessRefresh(t *testing.T) {
	for _, scope := range []string{"default", "staging"} {
		t.Run(scope, func(t *testing.T) {
			f, b := newIncidentSignalsFixture(t, scope == "staging")
			f.mode.Store("both")
			opts := Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetCore, ToolsetDiagnose, ToolsetRelease, ToolsetOperate}}
			c, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
			a := catalogWorkflowAgent(t, c, ctx)
			args := map[string]any{"app": "alpha"}
			if scope == "staging" {
				args["project"], args["environment"] = "shop", "staging"
			}
			scan := a.call(scanIncidentSignalsTool, args, false)
			end := decodeField[time.Time](t, scan, "window_end")
			fresh := decodeField[incidentFreshness](t, scan, "route_freshness")
			if fresh.Status != "current" || !fresh.FreshUntil.Equal(end.Add(api.AppHealthEvidenceMaxAge)) || fresh.RemainingSeconds < 0 {
				t.Fatalf("invalid scan deadline %+v", fresh)
			}
			findings := decodeField[[]incidentSignal](t, scan, "findings")
			if len(findings) != 2 {
				t.Fatal("expected both route signals")
			}
			for _, finding := range findings {
				for _, compact := range []bool{false, true} {
					original := maps.Clone(finding.Capture.Arguments)
					oldEnd := end.Add(-5 * time.Minute)
					original["window_end"], original["compact"] = oldEnd.Format(time.RFC3339), compact
					previous := a.call(finding.Capture.Tool, original, false)
					var before scopedIncidentBundle
					if err := json.Unmarshal(mustJSON(t, previous), &before); err != nil {
						t.Fatal(err)
					}
					if before.Freshness == nil || before.Freshness.Status != "expired" || before.Freshness.RemainingSeconds != 0 ||
						before.Freshness.RefreshedFrom != nil || before.RequestWindow == nil || !before.RequestWindow.End.Equal(oldEnd) ||
						before.VerificationBaseline == nil || before.Remediation == nil || before.Remediation.VerifyAfterChange != nil ||
						len(before.Remediation.RankedActions) != 1 {
						t.Fatalf("invalid historical %s bundle: freshness=%+v actions=%+v", finding.Kind, before.Freshness, before.Remediation)
					}
					step := before.Remediation.RankedActions[0]
					if step.Code != "refresh_incident" || step.Tool != finding.Capture.Tool || step.Risk != "low" ||
						step.Arguments["current"] != true || step.Arguments["expected_app_id"] != "app-one" ||
						step.Arguments["window_end"] != original["window_end"] || step.Arguments["route"] != original["route"] ||
						step.Arguments["signal"] != original["signal"] || step.Arguments["finding_environment_id"] != original["finding_environment_id"] {
						t.Fatalf("unsafe refresh %+v", step)
					}
					got := a.call(step.Tool, step.Arguments, false)
					var after scopedIncidentBundle
					if err := json.Unmarshal(mustJSON(t, got), &after); err != nil {
						t.Fatal(err)
					}
					if after.Compact != compact || after.Freshness == nil || after.Freshness.Status != "current" ||
						after.Freshness.RefreshedFrom == nil || !after.Freshness.RefreshedFrom.Equal(oldEnd) ||
						after.RequestWindow == nil || !after.RequestWindow.End.After(oldEnd) ||
						after.Scope != scope || after.EnvironmentID != before.EnvironmentID || after.VerificationBaseline == nil ||
						after.Diagnosis == nil || after.Diagnosis.Symptom != finding.Kind || after.Route.Selector != *finding.Route ||
						slices.Equal(previous["verification_baseline"], got["verification_baseline"]) {
						t.Fatalf("refresh lost %s scope or evidence, compact=%t freshness=%+v", finding.Kind, compact, after.Freshness)
					}
				}
			}
			if f.reads.Load() != 6 || f.captures.Load() != 4 {
				t.Fatalf("unexpected telemetry fanout %d %d", f.reads.Load(), f.captures.Load())
			}
		})
	}
}

func TestIncidentFreshnessRefusals(t *testing.T) {
	f, b := newIncidentSignalsFixture(t, true)
	opts := Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}
	c, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
	args := map[string]any{"app": "alpha", "project": "shop", "environment": "staging", "current": true, "route": "POST /checkout",
		"expected_app_id": "app-one", "window_end": time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Minute).Format(time.RFC3339),
		"serving_deployment_ids": []string{"current-release"}, "finding_environment_id": "env-stage"}
	for _, tc := range []struct {
		key   string
		value any
		code  string
	}{
		{"route", nil, "invalid_argument"}, {"expected_app_id", nil, "invalid_argument"}, {"finding_environment_id", nil, "invalid_argument"},
		{"expected_app_id", "app-other", "identity_changed"}, {"finding_environment_id", "env-other", "identity_changed"},
		{"serving_deployment_ids", []string{"old-release"}, routeServingReleasesChanged},
		{"serving_deployment_ids", nil, "invalid_argument"}, {"window_end", nil, "invalid_argument"}, {"current", false, "invalid_argument"},
		{"top_route", true, "invalid_argument"}, {"signal", "auto", "invalid_argument"},
	} {
		input := maps.Clone(args)
		if tc.value == nil {
			delete(input, tc.key)
		} else {
			input[tc.key] = tc.value
		}
		got := callTool(t, ctx, c, "gregale_get_scoped_incident_bundle", input, true)
		if decodeField[string](t, got, "code") != tc.code {
			t.Fatalf("%s %v: %s", tc.key, tc.value, got["code"])
		}
	}
	f.mode.Store("stale")
	callTool(t, ctx, c, "gregale_get_scoped_incident_bundle", args, true)
	if f.captures.Load() != 0 || f.reads.Load() != 0 {
		t.Fatal("rejected refresh read diagnostic evidence")
	}
}

func TestIncidentFreshnessScopeRace(t *testing.T) {
	f, base := newIncidentSignalsFixture(t, false)
	var samples atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/alpha/debug/requests/route-recovery":
			end, _ := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
			ev, _ := runtimeFixture(end, "oom")
			ev.Scope, ev.ProjectID, ev.EnvironmentID = api.DefaultEnvScope, "", ""
			ev.ServingDeploymentIDs = []string{"other-release"}
			_ = json.NewEncoder(w).Encode(ev)
		case "/v1/apps/alpha", "/v1/apps/alpha/health":
			base.Config.Handler.ServeHTTP(w, r)
		default:
			samples.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}
	c, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	args := scopedIncidentArgs{appArgs: appArgs{App: "alpha"}, Route: "POST /checkout", Current: true}
	got := callTool(t, ctx, c, "gregale_get_scoped_incident_bundle", args, false)
	if got["remediation"] != nil || got["verification_baseline"] != nil || got["diagnosis"] != nil || samples.Load() != 0 {
		t.Fatal("release drift exposed evidence")
	}
	opts.APIBase = base.URL
	opts.Environments = &EnvironmentConsent{}
	_, m, err := newManagementServer(api.NewClient(base.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.captureScopedIncident(ctx, args); err == nil || f.captures.Load() != 0 {
		t.Fatal("unconsented current read")
	}
	m.opts.Environments.RequestReadApps = map[string]string{"alpha": "app-one"}
	read, err := m.captureScopedIncident(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	delete(m.opts.Environments.RequestReadApps, "alpha")
	if read.check(ctx) == nil {
		t.Fatal("served evidence after consent revocation")
	}
}
