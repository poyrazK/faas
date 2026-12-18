package mcpmanagement

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func recoveryHealthFixture(at time.Time, deployment string, requests, failures int64) api.AppHealthResponse {
	return api.AppHealthResponse{
		AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-stage", Scope: "staging",
		Status: "healthy", Phase: "serving", EvaluatedAt: at.Format(time.RFC3339Nano), ValidForSeconds: 120,
		MetricsAsOf: at.Format(time.RFC3339Nano), ServingDeploymentIDs: []string{deployment},
		Requests: &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{deployment},
			WindowSeconds: 300, RequestCount: requests, ServerErrors: failures},
	}
}

func TestIncidentRecoveryRetriesPinnedCompletion(t *testing.T) {
	const deploymentID = "fixed-release"
	now := time.Now().UTC()
	health := recoveryHealthFixture(now, deploymentID, 1000, 0)
	completedAt := now.Add(-10 * time.Minute)
	pin := RecoveryRolloutReference{DeploymentID: deploymentID, CompletedAt: completedAt}
	for _, tc := range []struct {
		name, reason string
		completedAt  time.Time
	}{
		{name: "temporary read failure", reason: "rollout_pending"},
		{name: "different recorded completion", reason: "saved_rollout_unconfirmed", completedAt: completedAt.Add(time.Minute)},
		{name: "matching recorded completion", completedAt: completedAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Path != "/v1/deployments/"+deploymentID {
					t.Errorf("unexpected rollout read: %s", r.URL.Path)
				}
				if tc.completedAt.IsZero() {
					api.WriteProblem(w, api.ErrCapacity("deployment temporarily unavailable").WithHeader("Retry-After", "90"))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: deploymentID, AppID: health.AppID,
					Scope: health.Scope, Status: "live", TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &tc.completedAt})
			}))
			defer server.Close()
			out := &RecoveryVerification{App: "checkout", AppID: health.AppID, Scope: health.Scope, CheckedAt: now}
			m := &management{client: api.NewClient(server.URL, testToken)}
			if err := m.resumeRecoveryRollout(t.Context(), out, health, pin, now); err != nil {
				t.Fatal(err)
			}
			out.setRetryGuidance()
			if reads.Load() != 1 || out.Reason != tc.reason {
				t.Fatalf("rollout recheck lost its state: reads=%d result=%+v", reads.Load(), out)
			}
			switch tc.reason {
			case "rollout_pending":
				if out.RetryAt == nil || out.RetryAt.Sub(now) < 90*time.Second || out.Change != nil || out.RolloutForResume() != nil {
					t.Fatalf("temporary read did not keep the known completion pinned: %+v", out)
				}
			case "saved_rollout_unconfirmed":
				if out.RetryAt != nil || out.Change != nil {
					t.Fatalf("mismatched completion was accepted or retried: %+v", out)
				}
			default:
				if next := out.RolloutForResume(); next == nil || next.DeploymentID != deploymentID || !next.CompletedAt.Equal(completedAt) {
					t.Fatalf("matching completion did not retain the pin: %+v", out)
				}
			}
		})
	}
}

func TestIncidentRecoveryMetadataRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name, path, reason string
		rollback           bool
	}{
		{"rollback", "/v1/apps/checkout/rollbacks/00000000-0000-4000-8000-000000000569", "rollback_operation_unavailable", true},
		{"serving period", "/v1/deployments/fixed-release", "serving_period_unconfirmed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("unexpected metadata request: %s", r.URL)
				}
				problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
				api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
			}))
			defer server.Close()
			now := time.Now().UTC()
			health := recoveryHealthFixture(now, "fixed-release", 1000, 0)
			out := &RecoveryVerification{App: "checkout", AppID: health.AppID, Scope: health.Scope, CheckedAt: now}
			m := &management{client: api.NewClient(server.URL, testToken)}
			var err error
			if tc.rollback {
				err = m.recoveryRollbackBoundary(t.Context(), out, health, "00000000-0000-4000-8000-000000000569", nil)
			} else {
				out.Change = &recoveryChange{At: now.Add(-20 * time.Minute), Basis: "supplied_completion_time"}
				err = m.confirmAppRecoveryServingPeriod(t.Context(), out, health, now)
			}
			out.setRetryGuidance()
			if err != nil || out.Reason != tc.reason || out.RetryAt == nil || out.RetryAt.Sub(now) < 90*time.Second {
				t.Fatalf("metadata read lost its backoff: error=%v reason=%q checked_at=%s retry_at=%v", err, out.Reason, now, out.RetryAt)
			}
		})
	}
}

func TestRecoveryBaselineToleratesClockSkew(t *testing.T) {
	now := time.Date(2026, time.December, 3, 10, 0, 0, 0, time.UTC)
	health := recoveryHealthFixture(now.Add(2*time.Second), "release-one", 100, 20)
	observation := observeRecoveryRequests(health, now)
	if observation == nil {
		t.Fatal("fresh request measurements were discarded")
	}
	if err := new(management).setRecoveryBaseline(&RecoveryVerification{}, recoveryBaseline{Observation: observation}, now); err != nil {
		t.Fatalf("could not use the captured baseline: %v", err)
	}
	outside := now.Add(api.AppHealthClockSkewAllowance + time.Second)
	health = recoveryHealthFixture(outside, "release-one", 100, 20)
	if observeRecoveryRequests(health, now) != nil {
		t.Fatal("accepted observations beyond the skew tolerance")
	}
	observation.EvaluatedAt, observation.MetricsAsOf = outside, outside
	if err := new(management).setRecoveryBaseline(&RecoveryVerification{}, recoveryBaseline{Observation: observation}, now); err == nil {
		t.Fatal("accepted a saved baseline beyond the skew tolerance")
	}
}

func TestIncidentRecoveryVerdicts(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name             string
		requests, errors int64
		mutate           func(*RecoveryVerification, *api.AppHealthResponse)
		verdict, reason  string
	}{
		{name: "enough successful traffic", requests: 100, errors: 2, verdict: "recovered", reason: "http_5xx_below_threshold"},
		{name: "failure threshold met", requests: 100, errors: 5, verdict: "still_failing", reason: "http_5xx_threshold_met"},
		{name: "healthy idle", verdict: "inconclusive", reason: "insufficient_traffic"},
		{name: "too few requests", requests: 49, verdict: "inconclusive", reason: "insufficient_traffic"},
		{name: "all requests failed", requests: 8, errors: 8, verdict: "still_failing", reason: "http_5xx_threshold_met"},
		{name: "above rate with too few errors", requests: 50, errors: 4, verdict: "inconclusive", reason: "insufficient_error_samples"},
		{name: "overlapping window", requests: 100, mutate: func(out *RecoveryVerification, _ *api.AppHealthResponse) {
			out.Change.At = now.Add(-5 * time.Minute)
		}, verdict: "inconclusive", reason: "post_change_window_pending"},
		{name: "pending window without counters", mutate: func(out *RecoveryVerification, h *api.AppHealthResponse) {
			out.Change.At = now.Add(-5 * time.Minute)
			h.Requests.Known = false
			h.Checks = []api.AppHealthCheck{{Code: "requests", Reason: "requests_unobserved"}}
		}, verdict: "inconclusive", reason: "post_change_window_pending"},
		{name: "change predates the baseline", requests: 100, mutate: func(out *RecoveryVerification, _ *api.AppHealthResponse) {
			out.Change.At = now.Add(-30 * time.Minute)
		}, verdict: "inconclusive", reason: "change_precedes_baseline"},
		{name: "missing change time", requests: 100, mutate: func(out *RecoveryVerification, _ *api.AppHealthResponse) {
			out.Change = nil
		}, verdict: "inconclusive", reason: "change_time_unavailable"},
		{name: "stale assessment", requests: 100, mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.EvaluatedAt = now.Add(-3 * time.Minute).Format(time.RFC3339Nano)
		}, verdict: "inconclusive", reason: "stale_health"},
		{name: "stale metrics", requests: 100, mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.MetricsAsOf = now.Add(-3 * time.Minute).Format(time.RFC3339Nano)
		}, verdict: "inconclusive", reason: "stale_request_evidence"},
		{name: "quiet scope without counters", mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.Requests.Known = false
			h.Checks = []api.AppHealthCheck{{Code: "requests", Reason: "requests_unobserved"}}
		}, verdict: "inconclusive", reason: "insufficient_traffic"},
		{name: "unconfirmed coverage", requests: 100, mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.Requests.Known = false
			h.Checks = []api.AppHealthCheck{{Code: "requests", Reason: "request_coverage_incomplete"}}
		}, verdict: "inconclusive", reason: "incomplete_request_coverage"},
		{name: "service split not yet confirmed", requests: 100, mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.ServingDeploymentIDs = []string{"old-release", "new-release"}
			h.Requests.DeploymentIDs = h.ServingDeploymentIDs
			h.Requests.Known = false
			h.Checks = []api.AppHealthCheck{{Code: "requests", Reason: "serving_period_unconfirmed", Detail: "Wait for the gateways to acknowledge the service traffic split."}}
		}, verdict: "inconclusive", reason: "serving_period_unconfirmed"},
		{name: "coverage from another release", requests: 100, mutate: func(_ *RecoveryVerification, h *api.AppHealthResponse) {
			h.Requests.DeploymentIDs = []string{"old-release"}
		}, verdict: "inconclusive", reason: "request_evidence_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			past := now.Add(-20 * time.Minute)
			base := observeRecoveryRequests(recoveryHealthFixture(past, "old-release", 100, 20), past)
			out := RecoveryVerification{Baseline: *base, Change: &recoveryChange{At: now.Add(-10 * time.Minute)}}
			health := recoveryHealthFixture(now, "new-release", tc.requests, tc.errors)
			if tc.mutate != nil {
				tc.mutate(&out, &health)
			}
			out.assess(health, now)
			out.CheckedAt = now
			out.setRetryGuidance()
			if out.Verdict != tc.verdict || out.Reason != tc.reason {
				t.Fatalf("verdict=%q reason=%q, want %q / %q", out.Verdict, out.Reason, tc.verdict, tc.reason)
			}
			if tc.name == "healthy idle" && (out.Current == nil || out.Current.ErrorRatePct != nil) {
				t.Fatal("an idle window must not have a measured error rate")
			}
			if out.Reason == "post_change_window_pending" {
				if out.RetryAt == nil || !out.RetryAt.Equal(now.Add(api.AppHealthCollectionTimeout)) {
					t.Fatalf("incorrect first eligible app-wide check: %+v", out)
				}
			} else if out.Reason == "serving_period_unconfirmed" {
				if out.RetryAt == nil || !out.RetryAt.Equal(now.Add(recoveryRolloutPollInterval)) || out.Summary != health.Checks[0].Detail {
					t.Fatalf("expected to retry after the serving handoff: %+v", out)
				}
			} else if out.RetryAt != nil {
				t.Fatalf("unexpected retry time for %s: %s", out.Reason, out.RetryAt)
			}
			if out.Reason == "insufficient_traffic" {
				if out.Traffic == nil || out.Traffic.MinimumRequests != api.AppHealthMinRequests ||
					(out.Traffic.ObservedRequests == nil) != (out.Current == nil) ||
					out.Traffic.ObservedRequests != nil && *out.Traffic.ObservedRequests != tc.requests {
					t.Fatalf("wrong traffic guidance: %+v", out.Traffic)
				}
			} else if out.Traffic != nil {
				t.Fatalf("unexpected traffic guidance for %s", out.Reason)
			}
		})
	}
}

func TestRouteClientWindowToleratesClockSkew(t *testing.T) {
	minute := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	serverCutoff := minute.Add(api.RouteHealthIngestionLag)
	clientTime := serverCutoff.Add(api.AppHealthClockSkewAllowance)
	if got := api.DebugRouteClientWindowEnd(clientTime); !got.Equal(api.DebugRouteRecoveryWindowEnd(serverCutoff)) {
		t.Fatalf("window at server cutoff = %s, want %s", got, minute)
	}
	justBefore := clientTime.Add(-time.Nanosecond)
	if got, allowed := api.DebugRouteClientWindowEnd(justBefore), api.DebugRouteRecoveryWindowEnd(serverCutoff.Add(-time.Nanosecond)); !got.Equal(allowed) {
		t.Fatalf("ahead client chose %s before the server cutoff, want %s", got, allowed)
	}
	// A server-stamped app baseline may be ahead of the local clock even
	// when the closed route window had to be chosen conservatively.
	routeEnd := api.DebugRouteClientWindowEnd(justBefore)
	route := recoveryRouteBaseline{Selector: api.DebugRouteSelector{Method: "GET", Path: "/checkout"},
		Observation: recoveryObservation{ServingDeploymentIDs: []string{"deployment"}, EvaluatedAt: routeEnd,
			MetricsAsOf: routeEnd, WindowSeconds: 300, RequestCount: 100, ServerErrors: 12}}
	app := route.Observation
	app.EvaluatedAt = justBefore.Add(api.AppHealthClockSkewAllowance)
	app.MetricsAsOf = app.EvaluatedAt
	if !route.valid(app) {
		t.Fatal("the conservative route window no longer matches the app baseline")
	}
}

func TestIncidentRecoveryRouteRetryGuidance(t *testing.T) {
	minute := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	selector := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, offset := range []time.Duration{0, time.Millisecond} {
		t.Run(offset.String(), func(t *testing.T) {
			out := RecoveryVerification{Route: &selector, CheckedAt: minute.Add(4 * time.Minute),
				Change: &recoveryChange{At: minute.Add(offset)}, Verdict: "inconclusive", Reason: "post_change_window_pending"}
			out.setRetryGuidance()
			want := minute.Add(api.AppHealthMetricsWindow + api.DebugRouteClientWindowDelay)
			if offset != 0 {
				want = want.Add(time.Minute)
			}
			if out.RetryAt == nil || !out.RetryAt.Equal(want) {
				t.Fatalf("retry at %v, want %v", out.RetryAt, want)
			}
			if api.DebugRouteClientWindowEnd(want).Add(-api.AppHealthMetricsWindow).Before(out.Change.At) ||
				!api.DebugRouteClientWindowEnd(want.Add(-time.Nanosecond)).Add(-api.AppHealthMetricsWindow).Before(out.Change.At) {
				t.Fatal("retry time does not match the first completely post-change route window")
			}
		})
	}
	out := RecoveryVerification{Route: &selector, CheckedAt: minute.Add(45 * time.Second),
		Current: &recoveryObservation{RequestCount: 17, MetricsAsOf: minute}, Verdict: "inconclusive", Reason: "insufficient_traffic"}
	out.setRetryGuidance()
	want := minute.Add(time.Minute + api.DebugRouteClientWindowDelay)
	if out.RetryAt == nil || !out.RetryAt.Equal(want) || out.Traffic == nil ||
		out.Traffic.ObservedRequests == nil || *out.Traffic.ObservedRequests != 17 || out.Traffic.MinimumRequests != api.AppHealthMinRequests {
		t.Fatalf("incorrect guidance for sparse route traffic: %+v", out)
	}
}

func TestIncidentRecoveryScopedReadAndConsent(t *testing.T) {
	for _, mode := range []string{"native", "explicit time", "same release", "split traffic", "rolling out", "missing completion", "pending service handoff",
		"pinned ongoing", "pinned split after completion", "pinned completed", "pinned aborted", "pinned failed", "pinned replaced",
		"recent promotion", "pinned recent promotion", "earlier promotion", "explicit recent promotion", "rollback recent promotion",
		"explicit recent rollout", "explicit stable split", "explicit split serving period unconfirmed", "explicit same-release fallback",
		"explicit pending service promotion", "explicit recent service handoff", "explicit settled service handoff",
		"recreated environment", "explicit environment replaced during verification", "health access denied",
		"default rollback target replaced", "MCP release replaced", "MCP allowed", "MCP denied"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			before := now.Add(-20 * time.Minute)
			prior := recoveryHealthFixture(before, "old-release", 100, 20)
			environment := prior.Scope
			if mode == "default rollback target replaced" {
				prior.Scope, prior.EnvironmentID, prior.ProjectID = api.DefaultEnvScope, "", ""
				environment = ""
			}
			servingChanged := mode == "default rollback target replaced" || mode == "MCP release replaced"
			priorResult, _ := json.Marshal(prior)
			bundle := scopedIncidentBundle{SchemaVersion: ScopedIncidentBundleSchema, App: "checkout", AppID: prior.AppID, ProjectID: prior.ProjectID,
				EnvironmentID: prior.EnvironmentID, Scope: prior.Scope, Triage: api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors},
				Health: incidentBundleSection{Status: "ok", ReadFinishedAt: before.Format(time.RFC3339Nano), Result: priorResult}}
			// The original bundle format works for CLI files from before the
			// compact MCP baseline was added.
			data, _ := json.Marshal(bundle)
			d := "fixed-release"
			if mode == "same release" || mode == "explicit time" {
				d = "old-release"
			}
			health := recoveryHealthFixture(now, d, 100, 0)
			health.Scope, health.EnvironmentID, health.ProjectID = prior.Scope, prior.EnvironmentID, prior.ProjectID
			switch mode {
			case "split traffic", "pinned ongoing", "pinned split after completion", "explicit stable split", "explicit split serving period unconfirmed":
				health.ServingDeploymentIDs = []string{d, "old-release"}
				health.Requests.DeploymentIDs = health.ServingDeploymentIDs
			case "pinned aborted", "pinned failed", "pinned replaced":
				health.ServingDeploymentIDs = []string{"some-other-release"}
			}
			if mode == "recreated environment" {
				health.EnvironmentID = "another-env"
			}
			if strings.HasPrefix(mode, "MCP ") {
				health.Requests.ServerErrors = 24
				health.Triage = &api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors,
					Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, DeploymentID: d, RequestID: "row-failing"}}
			}
			fixAt := now.Add(-10 * time.Minute)
			promotedAt := now.Add(-2 * time.Minute)
			const rollbackID = "f83f2371-c5a8-4f97-9267-8cf19a41623a"
			var rolloutReads, healthReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("verification performed a mutation: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: prior.AppID, Slug: "checkout", ProjectID: prior.ProjectID})
				case "/v1/projects/shop":
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: prior.ProjectID, Slug: "shop"}, Workloads: []api.ProjectWorkloadResponse{{Slug: "checkout"}}})
				case "/v1/projects/shop/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: prior.EnvironmentID, Slug: "staging", ProjectID: prior.ProjectID})
				case "/v1/apps/checkout/health":
					if r.URL.Query().Get("environment") != environment {
						t.Errorf("verification used a different scope: %s", r.URL)
					}
					if mode == "health access denied" {
						api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "scope_denied", "Forbidden", "health access revoked"))
						return
					}
					current := health
					read := healthReads.Add(1)
					if mode == "explicit environment replaced during verification" && rolloutReads.Load() != 0 {
						current.EnvironmentID = "replacement-env"
					}
					if servingChanged && rolloutReads.Load() != 0 {
						current = recoveryHealthFixture(time.Now().UTC(), "replacement-release", 100, 50)
						current.Scope, current.EnvironmentID, current.ProjectID = prior.Scope, prior.EnvironmentID, prior.ProjectID
					}
					if mode == "explicit split serving period unconfirmed" && read == 2 {
						current.MetricsAsOf = ""
						current.Requests = &api.AppHealthRequests{Coverage: "serving_deployments", DeploymentIDs: current.ServingDeploymentIDs}
						current.Checks = []api.AppHealthCheck{{Code: "requests", Reason: "serving_period_unconfirmed"}}
					}
					_ = enc.Encode(current)
				case "/v1/apps/checkout/rollbacks/" + rollbackID:
					_ = enc.Encode(api.RollbackOperation{
						ID: rollbackID, AppID: prior.AppID, Scope: prior.Scope, TargetDeploymentID: d,
						Status: "complete", AuditID: "audit-entry", CreatedAt: before, CompletedAt: &fixAt,
					})
				case "/v1/deployments/fixed-release", "/v1/deployments/old-release":
					read := rolloutReads.Add(1)
					deployment := api.DeploymentResponse{ID: d, AppID: prior.AppID, Scope: prior.Scope, Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &fixAt}
					if mode == "pending service handoff" {
						deployment.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", MissingGateways: []string{"gateway-one"}}
					}
					switch mode {
					case "recent promotion", "pinned recent promotion", "explicit recent promotion", "rollback recent promotion":
						deployment.PromotedAt = &promotedAt
					case "explicit recent rollout":
						deployment.RolloutCompletedAt = &promotedAt
					case "explicit same-release fallback":
						if read == 2 {
							deployment.PromotedAt = &now
						}
					case "explicit pending service promotion":
						deployment.RolloutState, deployment.RolloutCompletedAt = "rolling_out", nil
						deployment.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{
							Action: "promote", Phase: "routing", MissingGateways: []string{"gateway-one"},
						}
					case "explicit recent service handoff", "explicit settled service handoff":
						completed := promotedAt
						if mode == "explicit settled service handoff" {
							completed = fixAt.Add(time.Minute)
						}
						deployment.PromotedAt, deployment.RolloutCompletedAt = &fixAt, &completed
						deployment.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", Phase: "complete", CompletedAt: &completed}
					case "earlier promotion":
						deployment.PromotedAt = new(now.Add(-8 * time.Minute))
					case "rolling out", "pinned ongoing":
						deployment.RolloutState, deployment.RolloutCompletedAt = "rolling_out", nil
					case "missing completion":
						deployment.RolloutCompletedAt = nil
					case "pinned aborted":
						deployment.RolloutState, deployment.TrafficPercent = "aborted", 0
					case "pinned failed":
						deployment.Status = "failed"
					}
					_ = enc.Encode(deployment)
				default:
					t.Errorf("unexpected verification read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			var out RecoveryVerification
			if strings.HasPrefix(mode, "MCP ") {
				grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
					Project: "shop", ProjectID: prior.ProjectID, Environment: prior.Scope, EnvironmentID: prior.EnvironmentID,
					Apps: map[string]string{"checkout": prior.AppID},
				}}}
				if mode != "MCP denied" {
					grants.RequestReadApps = map[string]string{"checkout": prior.AppID}
				}
				cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken,
					Environments: grants, AllowedApps: map[string]string{"checkout": prior.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
				result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", verifyRecoveryArgs{
					appArgs: appArgs{App: bundle.App, Project: "shop", Environment: bundle.Scope}, Baseline: *incidentRecoveryBaseline(bundle),
				}, false)
				encoded, _ := json.Marshal(result)
				if err := json.Unmarshal(encoded, &out); err != nil {
					t.Fatalf("invalid MCP verification: %v %s", err, encoded)
				}
				e := out.Effectiveness
				if e == nil || servingChanged && (e.Status != "inconclusive" || e.Measurement != nil || e.Investigate != nil) {
					t.Fatalf("invalidated app observation: %s", encoded)
				}
				if !servingChanged {
					if e.Status != "regressed" || e.Measurement == nil || e.Measurement.Before != 20 || e.Measurement.After != 24 ||
						e.Measurement.Delta != 4 || (e.Investigate != nil) != (mode == "MCP allowed") {
						t.Fatalf("incorrect change or unauthorized investigation: %s", encoded)
					}
					if out.Verdict != "still_failing" || out.Reason != "http_5xx_threshold_met" {
						t.Fatalf("invalid MCP verification: %s", encoded)
					}
					if allowed := mode == "MCP allowed"; allowed != (out.Recovery != nil) || allowed != strings.Contains(string(encoded), "row-failing") {
						t.Fatalf("exact request handoff did not follow consent: %s", encoded)
					}
				}
			} else {
				options := RecoveryVerificationOptions{}
				if strings.HasPrefix(mode, "explicit ") {
					options.After = fixAt.Format(time.RFC3339Nano)
				}
				if mode == "rollback recent promotion" || mode == "default rollback target replaced" {
					options.RollbackOperationID = rollbackID
				}
				if strings.HasPrefix(mode, "pinned ") {
					options.ExpectedRollout = &RecoveryRolloutReference{DeploymentID: d}
				}
				if mode == "pinned recent promotion" {
					options.ExpectedRollout.CompletedAt = fixAt
				}
				var err error
				out, err = VerifyIncidentRecoveryWithOptions(t.Context(), api.NewClient(server.URL, testToken), data, options)
				if mode == "health access denied" {
					var denied *api.APIError
					if !errors.As(err, &denied) || denied.Problem.Status != http.StatusForbidden || rolloutReads.Load() != 0 {
						t.Fatalf("scoped health access refusal was lost: %v", err)
					}
					return
				}
				if mode == "recreated environment" {
					if err == nil || rolloutReads.Load() != 0 {
						t.Fatal("a recreated environment must invalidate the captured baseline before rollout evidence is read")
					}
					return
				}
				if mode == "explicit environment replaced during verification" {
					var mismatch *inputError
					if !errors.As(err, &mismatch) || mismatch.code != "baseline_scope_changed" ||
						healthReads.Load() != 2 || rolloutReads.Load() != 1 || out.Verdict != "" {
						t.Fatalf("replacement environment let verification publish an old verdict: verdict=%q health=%d rollouts=%d error=%v",
							out.Verdict, healthReads.Load(), rolloutReads.Load(), err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if mode == "explicit same-release fallback" {
					if out.Verdict != "inconclusive" || out.Reason != "serving_period_unconfirmed" ||
						out.Current != nil || out.RetryAt == nil || !out.RetryAt.Equal(appRecoveryWindowEnd(now, api.AppHealthMetricsWindow)) ||
						!slices.Equal(out.ServingDeploymentIDs, []string{d}) || healthReads.Load() != 2 || rolloutReads.Load() != 2 {
						t.Fatalf("verification used telemetry from before the same-release fallback: health=%d deploy=%d result=%+v",
							healthReads.Load(), rolloutReads.Load(), out)
					}
					return
				}
				if mode == "explicit split serving period unconfirmed" {
					if out.Verdict != "inconclusive" || out.Reason != "serving_period_unconfirmed" ||
						out.RetryAt == nil || out.Next == nil || out.Current != nil || out.Change != nil ||
						!slices.Equal(out.ServingDeploymentIDs, health.ServingDeploymentIDs) || healthReads.Load() != 2 || rolloutReads.Load() != 0 {
						t.Fatalf("verification used traffic from an unconfirmed serving period: health=%d deployment=%d result=%+v",
							healthReads.Load(), rolloutReads.Load(), out)
					}
					return
				}
				if mode == "explicit pending service promotion" {
					if out.Verdict != "inconclusive" || out.Reason != "serving_period_unconfirmed" || out.RetryAt == nil || rolloutReads.Load() != 1 {
						t.Fatalf("expected to wait for the serving release's gateway handoff: %+v", out)
					}
					return
				}
				if mode == "explicit recent promotion" || mode == "rollback recent promotion" ||
					mode == "explicit recent service handoff" || mode == "explicit recent rollout" {
					if out.Verdict != "inconclusive" || out.Reason != "post_change_window_pending" ||
						out.RetryAt == nil || !out.RetryAt.Equal(appRecoveryWindowEnd(promotedAt, api.AppHealthMetricsWindow)) ||
						out.Change == nil || !out.Change.At.Equal(fixAt) || rolloutReads.Load() != 1 {
						t.Fatalf("explicit verification reused traffic from before the latest promotion: %+v", out)
					}
					return
				}
				if mode == "recent promotion" || mode == "pinned recent promotion" {
					pin := out.RolloutForResume()
					if out.Verdict != "inconclusive" || out.Reason != "post_change_window_pending" ||
						out.RetryAt == nil || !out.RetryAt.Equal(appRecoveryWindowEnd(promotedAt, api.AppHealthMetricsWindow)) ||
						pin == nil || !pin.CompletedAt.Equal(fixAt) {
						t.Fatalf("verification did not wait after the latest promotion while preserving the rollout receipt: %+v", out)
					}
					return
				}
				wantPending := mode == "pinned ongoing" || mode == "pinned split after completion"
				wantPinnedReason := map[string]string{
					"pinned ongoing": "rollout_pending", "pinned split after completion": "rollout_pending",
					"pinned aborted": "rollout_aborted", "pinned failed": "rollout_failed", "pinned replaced": "saved_rollout_not_serving",
				}[mode]
				if wantPinnedReason != "" {
					if out.Verdict != "inconclusive" || out.Reason != wantPinnedReason || out.Change != nil || out.Current != nil || rolloutReads.Load() != 1 {
						t.Fatalf("expected exact rollout check without a recovery verdict: %+v", out)
					}
					if wantPending {
						pin := out.RolloutForResume()
						if pin == nil || pin.DeploymentID != d || !pin.CompletedAt.IsZero() ||
							out.RetryAt == nil || !out.RetryAt.Equal(out.CheckedAt.Add(recoveryRolloutPollInterval)) {
							t.Fatalf("missing pinned rollout retry: %+v", out)
						}
					} else if out.RetryAt != nil || out.RolloutForResume() != nil {
						t.Fatalf("terminal rollout requested a retry: %+v", out)
					} else if replacement := out.RolloutReplacement; replacement == nil || replacement.PreviousDeploymentID != d ||
						!slices.Equal(replacement.CandidateDeploymentIDs, []string{"some-other-release"}) {
						t.Fatalf("missing scoped rollout replacement evidence: %+v", replacement)
					}
					return
				}
				wantDetection := map[string]string{
					"same release":            "baseline_deployment_still_serving",
					"split traffic":           "multiple_serving_deployments",
					"rolling out":             "rollout_in_progress",
					"missing completion":      "rollout_completion_missing",
					"pending service handoff": "service_handoff_unconfirmed",
				}[mode]
				if wantDetection != "" {
					reads := int32(1)
					if mode == "same release" {
						reads = 0
					}
					evidence := out.ChangeDetection
					if out.Verdict != "inconclusive" || out.Reason != "change_time_unavailable" || out.Change != nil ||
						evidence == nil || evidence.Reason != wantDetection || out.Summary != evidence.Summary ||
						!slices.Equal(evidence.ServingDeploymentIDs, health.ServingDeploymentIDs) || rolloutReads.Load() != reads {
						t.Fatalf("verification lost the unconfirmed rollout evidence: %+v", out)
					}
					if mode == "rolling out" || mode == "pending service handoff" {
						if out.Next == nil || out.Next.Tool != "gregale_get_deployment" || out.Next.Arguments["deployment_id"] != d {
							t.Fatalf("expected exact deployment inspection: %+v", out.Next)
						}
					}
					return
				}
				if !servingChanged && out.Verdict != "recovered" {
					t.Fatalf("scoped verification did not confirm recovery: %+v", out)
				}
			}
			if servingChanged {
				if out.Verdict != "inconclusive" || out.Reason != "serving_releases_changed" ||
					out.Current != nil || out.Change != nil || out.Recovery != nil || out.RetryAt == nil ||
					!slices.Equal(out.ServingDeploymentIDs, []string{"replacement-release"}) ||
					healthReads.Load() != 2 || rolloutReads.Load() != 1 {
					t.Fatalf("verification retained evidence from the superseded release: health=%d deployment=%d result=%+v",
						healthReads.Load(), rolloutReads.Load(), out)
				}
				return
			}
			wantBasis := "serving_rollout_completed"
			if strings.HasPrefix(mode, "explicit ") {
				wantBasis = "supplied_completion_time"
			}
			if out.Change == nil || out.ChangeDetection != nil || out.Change.Basis != wantBasis || !out.Change.At.Equal(fixAt) ||
				out.Current == nil || !strings.Contains(strings.Join(out.Current.ServingDeploymentIDs, ","), d) ||
				out.Baseline.ServingDeploymentIDs[0] != "old-release" {
				t.Fatalf("comparison lost scoped evidence: %+v", out)
			}
		})
	}
}
