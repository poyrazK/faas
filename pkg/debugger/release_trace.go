package debugger

import (
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const ReleaseTraceSampleLimit = 20

type ReleaseTraceSample struct {
	RequestID     string
	TraceID       string
	TraceInferred bool
	Spans         []byte
}

type ReleaseTraceSamples struct {
	RetainedSlowRequests int64
	Rows                 []ReleaseTraceSample
}

// ReleaseTraceBreakdown describes recorded dependency patterns. Each usable
// trace contributes at most once to a pattern, even if multiple retained rows
// refer to it or multiple calls appear on its critical path.
func ReleaseTraceBreakdown(route string, threshold int, baseline, target ReleaseTraceSamples) *api.DebugCompareTraceBreakdown {
	before, beforePatterns := releaseTraceCoverage(baseline)
	after, afterPatterns := releaseTraceCoverage(target)
	out := &api.DebugCompareTraceBreakdown{
		Route: route, SlowRequestThresholdMS: threshold, SampleLimit: ReleaseTraceSampleLimit,
		Baseline: before, Target: after, Patterns: []api.DebugCompareTracePattern{},
	}
	for _, kind := range []string{"postgresql", "other_database", "outbound_http"} {
		before, after := beforePatterns[kind], afterPatterns[kind]
		if before.Traces > 0 || after.Traces > 0 {
			out.Patterns = append(out.Patterns, api.DebugCompareTracePattern{Kind: kind, Baseline: before, Target: after})
		}
	}
	return out
}

func releaseTraceCoverage(sample ReleaseTraceSamples) (api.DebugCompareTraceCoverage, map[string]api.DebugCompareTraceOccurrences) {
	rows := sample.Rows[:min(len(sample.Rows), ReleaseTraceSampleLimit)]
	coverage := api.DebugCompareTraceCoverage{
		RetainedSlowRequests: sample.RetainedSlowRequests, InspectedRequests: len(rows),
		SampleTruncated: len(rows) < len(sample.Rows),
	}
	patterns := make(map[string]api.DebugCompareTraceOccurrences)
	tracePatterns := make(map[string]map[string]bool, len(rows))
	for _, row := range rows {
		if row.RequestID == "" || row.TraceID == "" || row.TraceInferred {
			continue
		}
		spans, truncated := ParseSpans(row.Spans)
		if truncated || !uniqueLatencySpanIDs(spans) || slices.ContainsFunc(spans, func(span api.DebugTelemetrySpan) bool {
			return span.TraceID != row.TraceID
		}) {
			continue
		}
		path := releaseTraceCriticalPath(spans)
		if path == nil || !path.Complete || path.DurationMS <= 0 {
			continue
		}
		seen, usable := tracePatterns[row.TraceID]
		if !usable {
			coverage.UsableTraces++
			seen = make(map[string]bool)
			tracePatterns[row.TraceID] = seen
		}
		for _, span := range path.Spans {
			kind := releaseTracePattern(span)
			if kind == "" || seen[kind] {
				continue
			}
			seen[kind] = true
			pattern := patterns[kind]
			pattern.Traces++
			if pattern.ExampleRequestID == "" {
				pattern.ExampleRequestID = row.RequestID
			}
			patterns[kind] = pattern
		}
	}
	return coverage, patterns
}

func releaseTraceCriticalPath(spans []api.DebugTelemetrySpan) *api.DebugRequestCriticalPath {
	spanIDs := make(map[string]bool, len(spans))
	for _, span := range spans {
		spanIDs[span.SpanID] = true
	}
	roots := 0
	for _, span := range spans {
		if !spanIDs[span.ParentSpanID] {
			roots++
		}
	}
	for i := range spans {
		span := &spans[i]
		serverSpan := strings.EqualFold(span.Kind, "SERVER") || strings.EqualFold(span.Kind, "SPAN_KIND_SERVER")
		if span.ParentSpanID == "" || spanIDs[span.ParentSpanID] || !serverSpan {
			continue
		}
		// Allow an off-process caller as a boundary. Older summaries lack
		// the hint, so only infer ingress for a graph with one root.
		if span.ParentRemote != nil && *span.ParentRemote || span.ParentRemote == nil && roots == 1 {
			span.ParentSpanID = ""
		}
	}
	return BuildCriticalPath(spans)
}

func releaseTracePattern(span api.DebugCriticalPathSpan) string {
	switch span.DependencyType {
	case "outbound_integration":
		if span.DependencyKind == "http" || span.DependencyKind == "https" {
			return "outbound_http"
		}
	case AppDependencyType, "managed_binding":
		switch span.DependencyKind {
		case "http", "https":
			if span.DependencyType == AppDependencyType {
				return "outbound_http"
			}
		case "postgres", "postgresql", "managed_postgres":
			return "postgresql"
		case "mysql", "mariadb", "sqlite", "mongodb", "redis", "valkey", "cassandra", "dynamodb", "mssql", "oracle", "cockroachdb":
			return "other_database"
		}
	}
	return ""
}
