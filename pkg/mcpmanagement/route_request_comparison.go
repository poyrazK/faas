package mcpmanagement

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/debugger"
)

// RouteRequestComparison compares two retained requests from one release.
type RouteRequestComparison struct {
	runtimeControl incidentRuntimeRequest
	Status         string                    `json:"status"`
	Reason         string                    `json:"reason,omitempty"`
	Summary        string                    `json:"summary"`
	DeploymentID   string                    `json:"deployment_id,omitempty"`
	Failed         *RouteComparedRequest     `json:"failed,omitempty"`
	Successful     *RouteComparedRequest     `json:"successful,omitempty"`
	Dependencies   []RouteComparedDependency `json:"dependencies,omitempty"`
	Truncated      bool                      `json:"truncated,omitempty"`
}

type RouteComparedRequest struct {
	HTTPStatus   int       `json:"http_status"`
	ReceivedAt   time.Time `json:"received_at"`
	ColdBoot     bool      `json:"cold_boot"`
	GuestOutcome string    `json:"guest_outcome,omitempty"`
	Inspect      *Recovery `json:"inspect"`
}

type RouteComparedDependency struct {
	Kind       string                      `json:"kind"`
	Label      string                      `json:"label"`
	Failed     *RouteDependencyObservation `json:"failed,omitempty"`
	Successful *RouteDependencyObservation `json:"successful,omitempty"`
}

type RouteDependencyObservation struct {
	Outcome       string  `json:"outcome"`
	Calls         int     `json:"calls"`
	MaxDurationMS float64 `json:"max_duration_ms,omitempty"`
}

func (m *management) captureRouteRequestComparison(ctx context.Context, target incidentRequestScope, evidence api.DebugRouteRecoveryEvidence, samples []api.DebugRouteRecoveryExample, primary *api.DebugRequestEvidenceResponse) *RouteRequestComparison {
	out := &RouteRequestComparison{Status: "unavailable"}
	if len(samples) == 0 || primary == nil || !matchesSingleRouteSample(samples[0], primary.Request) {
		out.Reason, out.Summary = "failure_sample_unavailable", "A single retained failure is needed to compare requests."
		return out
	}
	failed := samples[0]
	out.DeploymentID = failed.DeploymentID
	out.Failed = projectComparedRequest(target.app, failed, primary.Request)
	control := evidence.SuccessfulSample
	if control == nil {
		out.Reason, out.Summary = "success_sample_unavailable", "No matching retained 2xx was available for the selected failure."
		return out
	}
	success := api.DebugRouteRecoveryExample{RequestID: control.RequestID, DeploymentID: control.DeploymentID,
		Status: control.Status, ReceivedAt: control.ReceivedAt}
	if control.FailureRequestID != failed.RequestID || success.RequestID == failed.RequestID ||
		success.DeploymentID != failed.DeploymentID || success.Status < 200 || success.Status >= 300 ||
		validateRequestID(success.RequestID) != nil || success.ReceivedAt.Before(evidence.WindowStart) || !success.ReceivedAt.Before(evidence.WindowEnd) {
		out.Reason, out.Summary = "success_sample_mismatch", "The candidate 2xx could not be verified for this route and release."
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	ev, _, err := m.readIncidentRequest(ctx, target, evidence.ServingDeploymentIDs, routeSampleAction(success), &evidence.Route, 2)
	if err != nil || !matchesSingleRouteSample(success, ev.Request) {
		out.Reason, out.Summary = "success_evidence_unavailable", "The selected 2xx request evidence could not be verified."
		return out
	}
	out.Successful = projectComparedRequest(target.app, success, ev.Request)
	if len(evidence.RuntimeEvents) != 0 {
		out.runtimeControl = runtimeRequest(ev.Request, target.executionMode)
	}
	deps, partial, truncated := compareRouteDependencies(primary.Spans, ev.Spans)
	out.Dependencies, out.Truncated = deps, truncated || primary.SpansTruncated || ev.SpansTruncated
	if partial || out.Truncated || out.Failed.GuestOutcome == "" || out.Successful.GuestOutcome == "" {
		out.Status, out.Reason, out.Summary = "partial", "execution_evidence_incomplete", "Paired requests from the same release. Some execution evidence is unavailable or truncated."
	} else {
		out.Status, out.Summary = "available", "Paired requests from the same release using retained execution evidence."
	}
	return out
}

func projectComparedRequest(app string, sample api.DebugRouteRecoveryExample, request api.DebugTelemetryRequestItem) *RouteComparedRequest {
	out := &RouteComparedRequest{HTTPStatus: sample.Status, ReceivedAt: sample.ReceivedAt, ColdBoot: request.ColdBoot,
		Inspect: RequestEvidenceRecovery(app, sample.RequestID)}
	if guest := projectRequestGuest(request); guest.Status == "observed" {
		out.GuestOutcome = guest.Outcome
	}
	return out
}

type routeDependencyIdentity struct {
	typ, kind, name string
}

func routeDependencyGroup(span api.DebugTelemetrySpan) routeDependencyIdentity {
	kind := span.DependencyKind
	if kind == "postgres" {
		kind = "postgresql"
	}
	return routeDependencyIdentity{span.DependencyType, kind, span.DependencyName}
}

var routeDependencyLabels = map[string]string{
	"postgresql": "PostgreSQL", "mysql": "MySQL", "mariadb": "MariaDB", "mongodb": "MongoDB",
	"sqlite": "SQLite", "mssql": "SQL Server", "oracle": "Oracle", "dynamodb": "DynamoDB",
	"redis": "Redis", "http": "HTTP", "https": "HTTPS", "grpc": "gRPC", "kafka": "Kafka",
	"service_proxy": "Service proxy", "tcp": "TCP", "s3": "Object storage", "gcs": "Object storage",
	"managed_postgres": "Managed PostgreSQL", "kv": "Key-value store",
}

func routeDependencyObservations(spans []api.DebugTelemetrySpan) (map[routeDependencyIdentity]*RouteDependencyObservation, bool) {
	groups := map[routeDependencyIdentity]*RouteDependencyObservation{}
	incomplete := false
	for _, span := range spans {
		switch span.DependencyType {
		case debugger.AppDependencyType, "managed_binding", "outbound_integration":
		default:
			continue
		}
		key := routeDependencyGroup(span)
		if routeDependencyLabels[key.kind] == "" || (span.DependencyType == debugger.AppDependencyType && span.DependencyName == "") {
			incomplete = true
			continue
		}
		// Platform spans retain the type and kind without a destination name.
		observation := groups[key]
		if observation == nil {
			observation = &RouteDependencyObservation{}
			groups[key] = observation
		}
		outcome := "unreported"
		switch debugger.NormalizeSpanStatus(span.Status) {
		case "ok":
			outcome = "ok"
		case "error":
			outcome = "error"
			if strings.HasSuffix(dependencyFailureSignal(span), "_timeout") {
				outcome = "timeout"
			}
		default:
			incomplete = true
		}
		if routeDependencyOutcomeRank(outcome) > routeDependencyOutcomeRank(observation.Outcome) {
			observation.Outcome = outcome
		}
		observation.Calls++
		if span.DurationNanos <= uint64(24*time.Hour) {
			observation.MaxDurationMS = max(observation.MaxDurationMS, float64(span.DurationNanos)/float64(time.Millisecond))
		}
	}
	return groups, incomplete
}

func routeDependencyOutcomeRank(outcome string) int {
	switch outcome {
	case "timeout":
		return 4
	case "error":
		return 3
	case "unreported":
		return 2
	case "ok":
		return 1
	default:
		return 0
	}
}

func compareRouteDependencies(failedSpans, successfulSpans []api.DebugTelemetrySpan) (rows []RouteComparedDependency, partial, truncated bool) {
	failed, failedIncomplete := routeDependencyObservations(failedSpans)
	successful, successfulIncomplete := routeDependencyObservations(successfulSpans)
	partial = failedIncomplete || successfulIncomplete || len(failed) == 0 || len(successful) == 0
	keys := make([]routeDependencyIdentity, 0, len(failed)+len(successful))
	for key := range failed {
		keys = append(keys, key)
	}
	for key := range successful {
		if failed[key] == nil {
			keys = append(keys, key)
		}
	}
	rank := func(key routeDependencyIdentity) int {
		if f := failed[key]; f != nil {
			return routeDependencyOutcomeRank(f.Outcome)
		}
		return 0
	}
	slices.SortFunc(keys, func(a, b routeDependencyIdentity) int {
		return cmp.Or(cmp.Compare(rank(b), rank(a)), cmp.Compare(a.kind, b.kind), cmp.Compare(a.typ, b.typ), cmp.Compare(a.name, b.name))
	})
	const maxDifferences = 5
	for _, key := range keys {
		f, s := failed[key], successful[key]
		if f == nil || s == nil {
			partial = true
		}
		// Equal failures are counterevidence even when the timing and count
		// are identical. Only elide unchanged non-failure observations.
		if f != nil && s != nil && f.Outcome == s.Outcome && f.Calls == s.Calls && f.Outcome != "timeout" && f.Outcome != "error" {
			if f.MaxDurationMS == 0 || s.MaxDurationMS == 0 || math.Abs(f.MaxDurationMS-s.MaxDurationMS) < 10 {
				continue
			}
		}
		if len(rows) == maxDifferences {
			truncated = true
			break
		}
		rows = append(rows, RouteComparedDependency{Kind: key.kind, Label: routeDependencyLabels[key.kind], Failed: f, Successful: s})
	}
	return rows, partial, truncated
}
