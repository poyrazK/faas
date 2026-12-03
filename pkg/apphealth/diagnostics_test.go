package apphealth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReadinessDiagnosticsRetainIndependentFailures(t *testing.T) {
	e := healthEvidence()
	e.Nodes = nil
	e.Live[0].OverrideReadinessProbe = json.RawMessage(`{"path":"/ready"}`)
	e.Live[0].Sidecars = json.RawMessage(`[{"name":"proxy","type":"sidecar","primary_ingress":true,"readiness_probe":{"http_get":{"path":"/ready"}}},{"name":"optional","type":"sidecar","readiness_probe":{"http_get":{"path":"/ready"}}}]`)
	transition := e.Now.Add(-24 * time.Hour)
	e.Readiness["vm"] = map[string]state.InstanceReadiness{
		"primary_app": {Ready: false, At: transition}, "sidecar:optional": {Ready: false, At: e.Now},
	}
	out := Evaluate(e)
	if out.Status != Unhealthy || out.Capacity.Unready != 1 || out.Capacity.Unknown != 0 {
		t.Fatalf("%+v", out)
	}
	found := map[string]api.AppHealthFinding{}
	for _, check := range out.Checks {
		for _, f := range check.Findings {
			if f.InstanceID != "vm" || f.DeploymentID != "serving" {
				t.Fatalf("missing target: %+v", f)
			}
			found[f.Source] = f
		}
	}
	if len(found) != 3 || found["node"].Reason != "node_evidence_missing" || found["sidecar:proxy"].Reason != "readiness_missing" || found["primary_app"].Reason != "required_probe_unready" || found["primary_app"].ObservedAt != transition.Format(time.RFC3339Nano) {
		t.Fatalf("%+v", found)
	}
}

func TestReadinessDiagnosticsBoundWithoutTruncatingCapacity(t *testing.T) {
	e := healthEvidence()
	e.Instances = nil
	e.Nodes["node"] = state.ComputeNode{Lifecycle: state.NodeLifecycleUnavailable, LastHeartbeatAt: e.Now}
	for n := api.AppHealthFindingLimit + 10; n >= 0; n-- {
		e.Instances = append(e.Instances, state.Instance{ID: fmt.Sprintf("vm-%03d", n), DeploymentID: "serving", NodeID: "node", State: string(state.StateRunning)})
	}
	out := Evaluate(e)
	if out.Capacity.Unready != len(e.Instances) || out.Status != Unhealthy {
		t.Fatalf("%+v", out)
	}
	for _, check := range out.Checks {
		if check.Code == "readiness" && (len(check.Findings) != api.AppHealthFindingLimit || !check.FindingsTruncated || check.Findings[0].InstanceID != "vm-000") {
			t.Fatalf("%+v", check)
		}
	}
}

func TestReadinessDiagnosticsKeepFailureAheadOfMissingEvidence(t *testing.T) {
	e := healthEvidence()
	e.Nodes = nil
	e.Instances = nil
	e.Live[0].OverrideReadinessProbe = json.RawMessage(`{"path":"/ready"}`)
	for n := 0; n <= api.AppHealthFindingLimit; n++ {
		e.Instances = append(e.Instances, state.Instance{ID: fmt.Sprintf("vm-%03d", n), DeploymentID: "serving", State: string(state.StateRunning)})
	}
	failed := e.Instances[len(e.Instances)-1].ID
	e.Readiness[failed] = map[string]state.InstanceReadiness{"primary_app": {Ready: false, At: e.Now}}
	out := Evaluate(e)
	if out.Status != Unhealthy {
		t.Fatalf("%+v", out)
	}
	for _, c := range out.Checks {
		if c.Code == "readiness" && (len(c.Findings) != api.AppHealthFindingLimit || c.Findings[0].InstanceID != failed || c.Findings[0].Status != Fail || !c.FindingsTruncated) {
			t.Fatalf("%+v", c)
		}
	}
}

func TestRequestHealthSeverity(t *testing.T) {
	for _, tt := range []struct {
		name             string
		requests, errors int64
		status, reason   string
	}{
		{"isolated high-volume error", 10000, 1, Healthy, "request_errors_below_threshold"},
		{"low-volume errors", 10, 6, Unknown, "request_volume_insufficient"},
		{"low-volume all failed", 10, 10, Unhealthy, "request_all_failed"},
		{"few requests all failed", 4, 4, Unknown, "request_volume_insufficient"},
		{"minimum error count", 100, 4, Healthy, "request_errors_below_threshold"},
		{"warning boundary", 100, 5, Degraded, "request_error_rate_elevated"},
		{"severe boundary", 100, 25, Unhealthy, "request_error_rate_severe"},
		{"minimum volume", 50, 5, Degraded, "request_error_rate_elevated"},
		{"low-volume success", 10, 0, Healthy, "requests_observed"},
		{"no traffic", 0, 0, Healthy, "requests_unexercised"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := healthEvidence()
			e.Metrics.RequestCount, e.Metrics.ServerErrors = tt.requests, tt.errors
			if tt.requests > 0 {
				e.Metrics.ErrorRatePct = float64(tt.errors) / float64(tt.requests) * 100
			}
			out := Evaluate(e)
			if out.Status != tt.status || out.Requests == nil || !out.Requests.Known || out.Requests.ServerErrors != tt.errors {
				t.Fatalf("%+v", out)
			}
			check := out.Checks[len(out.Checks)-1]
			if check.Reason != tt.reason || out.Requests.Policy.MinimumRequests != api.AppHealthMinRequests {
				t.Fatalf("%+v", check)
			}
		})
	}
}

func TestRequestsWaitForServiceTrafficSplit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		known bool
	}{
		{name: "awaiting acknowledgement"},
		{name: "window crosses acknowledgement", age: time.Minute},
		{name: "complete post-acknowledgement window", age: api.AppHealthMetricsWindow, known: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := healthEvidence()
			e.Live[0].TrafficPercent = 75
			e.Live[0].ServiceRolloutHandoff = state.ServiceRolloutHandoff{
				Action: state.ServiceRolloutActionPromote, Phase: state.ServiceRolloutPhaseComplete,
				CompletedAt: new(e.Now.Add(-time.Hour)),
			}
			candidate := e.Live[0]
			candidate.ID, candidate.TrafficPercent = "candidate", 25
			candidate.ServiceRolloutHandoff = state.ServiceRolloutHandoff{
				Action: state.ServiceRolloutActionPromote, Phase: state.ServiceRolloutPhaseRouting,
				MissingGateways: []string{"gateway-one"},
			}
			if tc.age > 0 {
				candidate.ServiceRolloutHandoff.Phase = state.ServiceRolloutPhaseDraining
				candidate.ServiceRolloutHandoff.AcknowledgedAt = new(e.Now.Add(-tc.age))
				candidate.ServiceRolloutHandoff.MissingGateways = nil
			}
			e.Live = append(e.Live, candidate)
			out := Evaluate(e)
			check := out.Checks[len(out.Checks)-1]
			if out.Requests == nil || out.Requests.Known != tc.known || len(out.ServingDeploymentIDs) != 2 ||
				(!tc.known && check.Reason != "serving_period_unconfirmed") || (tc.known && check.Reason != "requests_observed") {
				t.Fatalf("incorrect request evidence across service traffic split: check=%+v requests=%+v", check, out.Requests)
			}
		})
	}
}

func TestCollectScopeRechecksTrafficSplitAfterRequestMetrics(t *testing.T) {
	for _, tc := range []struct {
		name           string
		weightsChange  bool
		generationBump bool
		wantReason     string
	}{
		{name: "same split in a different order", wantReason: "requests_observed"},
		{name: "next step with the same releases", weightsChange: true, wantReason: "serving_period_unconfirmed"},
		{name: "new handoff with the same weights", generationBump: true, wantReason: "serving_period_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := healthEvidence()
			primary := e.Live[0]
			primary.TrafficPercent = 75
			candidate := primary
			candidate.ID, candidate.TrafficPercent = "candidate", 25
			candidate.ServiceRolloutHandoff = state.ServiceRolloutHandoff{
				Action: state.ServiceRolloutActionPromote, Phase: state.ServiceRolloutPhaseDraining,
				AcknowledgedAt: new(time.Now().Add(-10 * time.Minute)),
			}
			store := &splitRequestEvidenceStore{before: []state.Deployment{primary, candidate}}
			if tc.weightsChange {
				primary.TrafficPercent, candidate.TrafficPercent = 50, 50
				candidate.ServiceRolloutHandoff.Phase = state.ServiceRolloutPhaseRouting
			}
			if tc.generationBump {
				candidate.ServiceRolloutHandoff.Generation++
			}
			store.after = []state.Deployment{candidate, primary}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				store.metricsStarted.Store(true)
				query := r.FormValue("query")
				value := int64(100)
				switch {
				case strings.Contains(query, "timestamp("):
					value = time.Now().Add(-time.Second).Unix()
				case strings.Contains(query, "count(count by"):
					value = 2
				case strings.Contains(query, `class="5xx"`), strings.Contains(query, "__other__"):
					value = 0
				}
				_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"value":[0,"%d"]}]}}`, value)
			}))
			defer server.Close()
			out := CollectScopeWith(t.Context(), store, promql.NewClient(server.URL, server.Client()), e.App, e.Scope, Options{MetricsAllowed: true})
			check := out.Checks[len(out.Checks)-1]
			if store.reads != 2 || check.Reason != tc.wantReason || out.Requests == nil ||
				out.Requests.Known != (tc.wantReason == "requests_observed") {
				t.Fatalf("reads=%d check=%+v requests=%+v", store.reads, check, out.Requests)
			}
		})
	}
}

type splitRequestEvidenceStore struct {
	before, after  []state.Deployment
	metricsStarted atomic.Bool
	reads          int
}

func (s *splitRequestEvidenceStore) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	s.reads++
	if s.metricsStarted.Load() {
		return s.after, nil
	}
	return s.before, nil
}

func (*splitRequestEvidenceStore) ListDeploymentsForApp(context.Context, string, int, int) ([]state.Deployment, error) {
	return nil, nil
}

func (*splitRequestEvidenceStore) ComputeNodeByID(context.Context, string) (state.ComputeNode, error) {
	return state.ComputeNode{}, nil
}

// A release nobody has called since its deploy has no request series; with
// the gateway's series present for other apps that reads as unexercised, not
// as unreadable telemetry (prod 2026-11-16: an idle gRPC service read unknown).
func TestRequestsUnobservedIsUnexercisedNotUnknown(t *testing.T) {
	e := healthEvidence()
	e.Metrics = appmetrics.RequestHealth{Source: appmetrics.SourceDegraded, Reason: appmetrics.RequestsUnobservedReason}
	out := Evaluate(e)
	check := out.Checks[len(out.Checks)-1]
	if out.Status != Healthy || check.Reason != appmetrics.RequestsUnobservedReason || check.Status != NotApplicable {
		t.Fatalf("status=%s check=%+v", out.Status, check)
	}
	e.Metrics.Reason = "request_evidence_unavailable"
	if out := Evaluate(e); out.Status != Unknown {
		t.Fatalf("missing telemetry must stay unknown: %s", out.Status)
	}
}
