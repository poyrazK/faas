package mcpmanagement

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/debugger"
	"github.com/onebox-faas/faas/pkg/events"
)

// RouteFailurePatterns describes signals recorded on a bounded sample. A
// request can contribute to several patterns, once per pattern.
type RouteFailurePatterns struct {
	Status            string                `json:"status"`
	Summary           string                `json:"summary"`
	SampleLimit       int                   `json:"sample_limit"`
	SampleCount       int                   `json:"sample_count"`
	ExaminedCount     int                   `json:"examined_count"`
	UnavailableCount  int                   `json:"unavailable_count"`
	UnclassifiedCount int                   `json:"unclassified_count"`
	TruncatedCount    int                   `json:"truncated_count"`
	Incomplete        bool                  `json:"incomplete"`
	Patterns          []RouteFailurePattern `json:"patterns"`
}

type RouteFailurePattern struct {
	Code           string    `json:"code"`
	Label          string    `json:"label"`
	RequestCount   int       `json:"request_count"`
	Representative *Recovery `json:"representative"`
}

var routeFailureLabels = map[string]string{
	"database_timeout":    "Database timeout",
	"database_error":      "Database error",
	"dependency_timeout":  "Dependency timeout",
	"dependency_error":    "Dependency error",
	"guest_handler_error": "Guest handler error",
	"guest_timeout":       "Guest execution timeout",
	"guest_canceled":      "Guest execution canceled",
	"startup_failure":     "Startup failure",
	"postgresql_timeout":  "PostgreSQL timeout",
	"postgresql_error":    "PostgreSQL error",
}

type routeFailureSample struct {
	patterns              *RouteFailurePatterns
	postgresCalls         []incidentPostgresCall
	runtimeRequests       []incidentRuntimeRequest
	runtimePrimary        *api.DebugRequestEvidenceResponse
	representative        *Recovery
	postgresTimeouts      RouteFailurePattern
	postgresErrors        RouteFailurePattern
	signalEvidenceMissing bool
}

func (s *routeFailureSample) strongestPostgres() *RouteFailurePattern {
	switch {
	case s.postgresTimeouts.RequestCount > 0 && s.postgresTimeouts.RequestCount >= s.postgresErrors.RequestCount:
		return &s.postgresTimeouts
	case s.postgresErrors.RequestCount > 0:
		return &s.postgresErrors
	default:
		return nil
	}
}

func (s *routeFailureSample) pattern(code string) *RouteFailurePattern {
	switch code {
	case "postgresql_timeout":
		return &s.postgresTimeouts
	case "postgresql_error":
		return &s.postgresErrors
	}
	for i := range s.patterns.Patterns {
		if p := &s.patterns.Patterns[i]; p.Code == code {
			return p
		}
	}
	return nil
}

func routeFailureSamples(e api.DebugRouteRecoveryEvidence) []api.DebugRouteRecoveryExample {
	var samples []api.DebugRouteRecoveryExample
	seen := map[string]bool{}
	limit := int(max(0, min(int64(api.DebugRouteFailureSampleLimit), e.ServerErrors)))
	for _, sample := range e.FailureSamples[:min(len(e.FailureSamples), limit)] {
		if !seen[sample.RequestID] {
			samples = append(samples, sample)
			seen[sample.RequestID] = true
		}
	}
	return samples
}

func routeSampleAction(sample api.DebugRouteRecoveryExample) *api.AppHealthNextAction {
	return &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, RequestID: sample.RequestID, DeploymentID: sample.DeploymentID}
}

func (m *management) captureRouteFailurePatterns(ctx context.Context, target incidentRequestScope, evidence api.DebugRouteRecoveryEvidence, samples []api.DebugRouteRecoveryExample, primaryID string, primary *api.DebugRequestEvidenceResponse, trackedSignal string) routeFailureSample {
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	reads := make([]*api.DebugRequestEvidenceResponse, len(samples))
	var pending sync.WaitGroup
	for i, sample := range samples {
		if !validRouteFailureExample(evidence, sample) {
			continue
		}
		if sample.RequestID == primaryID {
			reads[i] = primary
			continue
		}
		pending.Go(func() {
			ev, _, err := m.readIncidentRequest(ctx, target, evidence.ServingDeploymentIDs, routeSampleAction(sample), &evidence.Route, 5)
			if err == nil {
				reads[i] = &ev
			}
		})
	}
	pending.Wait()

	result := &RouteFailurePatterns{SampleLimit: api.DebugRouteFailureSampleLimit, SampleCount: len(samples), Patterns: []RouteFailurePattern{}}
	groups := map[string]*RouteFailurePattern{}
	capture := routeFailureSample{patterns: result,
		postgresTimeouts: RouteFailurePattern{Code: "postgresql_timeout", Label: routeFailureLabels["postgresql_timeout"]},
		postgresErrors:   RouteFailurePattern{Code: "postgresql_error", Label: routeFailureLabels["postgresql_error"]}}
	for i, sample := range samples {
		ev := reads[i]
		if ev == nil || !matchesSingleRouteSample(sample, ev.Request) {
			result.UnavailableCount++
			continue
		}
		result.ExaminedCount++
		if len(evidence.RuntimeEvents) != 0 {
			capture.runtimeRequests = append(capture.runtimeRequests, runtimeRequest(ev.Request, target.executionMode))
			if i == 0 && evidence.SuccessfulSample != nil {
				capture.runtimePrimary = ev
			}
		}
		if capture.representative == nil {
			capture.representative = RequestEvidenceRecovery(target.app, sample.RequestID)
		}
		if ev.SpansTruncated {
			result.TruncatedCount++
		}
		if trackedSignal != "" && !hasTrackedSignalEvidence(*ev, trackedSignal) {
			capture.signalEvidenceMissing = true
		}
		signals, postgresSignal := requestFailureSignals(*ev)
		if postgresSignal != "" && !ev.SpansTruncated && evidence.Coverage == "observed_only" && trackedSignal == "" {
			capture.postgresCalls = appendPostgresCalls(capture.postgresCalls, *ev, i, postgresSignal, nil, target.executionMode)
		}
		if len(signals) == 0 {
			result.UnclassifiedCount++
		}
		for code, label := range signals {
			group := groups[code]
			if group == nil {
				group = &RouteFailurePattern{Code: code, Label: label}
				groups[code] = group
			}
			addRouteFailureSample(group, target.app, sample.RequestID)
		}
		switch postgresSignal {
		case "database_timeout":
			addRouteFailureSample(&capture.postgresTimeouts, target.app, sample.RequestID)
		case "database_error":
			addRouteFailureSample(&capture.postgresErrors, target.app, sample.RequestID)
		}
	}
	for _, group := range groups {
		result.Patterns = append(result.Patterns, *group)
	}
	slices.SortFunc(result.Patterns, func(a, b RouteFailurePattern) int {
		return cmp.Or(cmp.Compare(b.RequestCount, a.RequestCount), cmp.Compare(a.Code, b.Code))
	})
	expected := min(int64(result.SampleLimit), evidence.ServerErrors)
	result.Incomplete = int64(result.SampleCount) < expected ||
		result.UnavailableCount+result.UnclassifiedCount+result.TruncatedCount > 0
	switch {
	case len(result.Patterns) > 1:
		result.Status, result.Summary = "mixed", "Sampled failures recorded different signals. A request can contribute to more than one pattern."
	case len(result.Patterns) == 0:
		result.Status, result.Summary = "incomplete", "No supported failure signal was available in the retained sample."
	case result.Incomplete:
		result.Status, result.Summary = "incomplete", "The sample includes a failure signal and has gaps in retained evidence."
	default:
		result.Status, result.Summary = "consistent", "The sampled failures share a recorded signal."
	}
	return capture
}

func addRouteFailureSample(pattern *RouteFailurePattern, app, requestID string) {
	if pattern.RequestCount == 0 {
		pattern.Representative = RequestEvidenceRecovery(app, requestID)
	}
	pattern.RequestCount++
}

func matchesSingleRouteSample(sample api.DebugRouteRecoveryExample, request api.DebugTelemetryRequestItem) bool {
	at, err := time.Parse(time.RFC3339Nano, request.ReceivedAt)
	return request.Count == 1 && request.EvidenceStatus != "request_id_only" &&
		request.ID == sample.RequestID && request.DeploymentID == sample.DeploymentID &&
		request.Status == sample.Status && err == nil && at.Equal(sample.ReceivedAt)
}

func requestFailureSignals(e api.DebugRequestEvidenceResponse) (map[string]string, string) {
	signals := map[string]string{}
	var postgresSignal string
	for _, span := range e.Spans {
		code := dependencyFailureSignal(span)
		if code == "" {
			continue
		}
		signals[code] = routeFailureLabels[code]
		if routeDependencyGroup(span).postgres() &&
			(code == "database_timeout" || postgresSignal == "") {
			postgresSignal = code
		}
	}
	if guest := projectRequestGuest(e.Request); guest.Status == "observed" {
		switch guest.Outcome {
		case "handler_error":
			signals["guest_handler_error"] = routeFailureLabels["guest_handler_error"]
		case "timeout":
			signals["guest_timeout"] = routeFailureLabels["guest_timeout"]
		case "canceled":
			signals["guest_canceled"] = routeFailureLabels["guest_canceled"]
		}
	}
	if e.Request.ColdBoot && e.Request.WakeID != "" {
		for _, event := range e.Timeline {
			if event.Phase == "wake" && event.Kind == events.WakeBootFailed && !event.Approximate {
				if at, err := time.Parse(time.RFC3339Nano, event.At); err == nil && !at.IsZero() {
					signals["startup_failure"] = routeFailureLabels["startup_failure"]
					break
				}
			}
		}
	}
	return signals, postgresSignal
}

func dependencyFailureSignal(span api.DebugTelemetrySpan) string {
	if debugger.NormalizeSpanStatus(span.Status) != "error" {
		return ""
	}
	switch span.DependencyType {
	case debugger.AppDependencyType, "managed_binding", "outbound_integration":
	default:
		return ""
	}
	database := isDatabaseDependencyKind(span.DependencyKind)
	switch strings.ToLower(span.ErrorType) {
	case "timeout", "timeouterror", "querytimeout", "querytimeouterror", "deadlineexceeded", "context.deadlineexceeded",
		"sockettimeoutexception", "java.net.sockettimeoutexception", "etimedout":
		if database {
			return "database_timeout"
		}
		return "dependency_timeout"
	}
	if database {
		return "database_error"
	}
	return "dependency_error"
}

func isDatabaseDependencyKind(kind string) bool {
	switch kind {
	case "postgres", "postgresql", "managed_postgres", "mysql", "mariadb", "mssql", "sqlite", "mongodb", "oracle", "dynamodb":
		return true
	}
	return false
}
