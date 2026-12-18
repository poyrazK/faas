package mcpmanagement

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbqueryerrors"
	"github.com/onebox-faas/faas/pkg/debugger"
)

// Only aggregate counts leave the bridge. Span identity, SQL, binding keys and
// error records are never included in the projection.
type incidentPostgresEvidence struct {
	Status            string `json:"status"`
	Reason            string `json:"reason"`
	SampleCount       int    `json:"sample_count"`
	TimedRequests     int    `json:"timed_requests"`
	ConnectionErrors  int    `json:"connection_limit_errors"`
	LockErrors        int    `json:"lock_errors"`
	ConnectionMatches int    `json:"connection_limit_requests"`
	LockMatches       int    `json:"lock_requests"`
	next              *Recovery
}

type incidentPostgresCall struct {
	sample     int
	signal     string
	start, end time.Time
}

func (g routeDependencyIdentity) postgres() bool {
	return (g.typ == debugger.AppDependencyType || g.typ == "managed_binding") &&
		(g.kind == "postgresql" || g.kind == "managed_postgres")
}

func matchedPostgresLatency(l *RouteLatencyIncident) *RouteLatencyDependencyTiming {
	if p := l.BaselineComparison; p != nil && p.Status == "available" && p.Dependency != nil &&
		p.BaselineDeploymentID == l.Baseline.DeploymentID && p.RegressedDeploymentID == l.Current.DeploymentID &&
		p.Dependency.RegressedMS > p.Dependency.BaselineMS && p.Dependency.group.postgres() {
		return &RouteLatencyDependencyTiming{group: p.Dependency.group, SlowMS: p.Dependency.RegressedMS, FasterMS: p.Dependency.BaselineMS}
	}
	if p := l.Comparison; p != nil && p.Status == "available" && p.Dependency != nil && p.Dependency.SlowMS > p.Dependency.FasterMS && p.Dependency.group.postgres() {
		return p.Dependency
	}
	return nil
}

func appendPostgresCalls(calls []incidentPostgresCall, ev api.DebugRequestEvidenceResponse, sample int, signal string, slow *RouteLatencyDependencyTiming, mode string) []incidentPostgresCall {
	at, until, ok := incidentRequestInterval(ev.Request, mode)
	if !ok {
		return calls
	}
	for _, span := range ev.Spans {
		group := routeDependencyGroup(span)
		if !group.postgres() {
			continue
		}
		if slow != nil {
			if group != slow.group || float64(span.DurationNanos)/float64(time.Millisecond) != slow.SlowMS {
				continue
			}
		} else if signal == "" || dependencyFailureSignal(span) != signal {
			continue
		}
		start, e1 := time.Parse(time.RFC3339Nano, span.StartTime)
		end, e2 := time.Parse(time.RFC3339Nano, span.EndTime)
		if e1 != nil || e2 != nil || !start.Before(end) || start.Before(at) || end.After(until) ||
			(span.DurationNanos != 0 && span.DurationNanos != uint64(end.Sub(start))) {
			continue
		}
		calls = append(calls, incidentPostgresCall{sample, signal, start, end})
	}
	return calls
}

// Reject weak and shared signals before any inventory or database lookup.
func postgresCandidate(route *RouteIncident, w *scopedIncidentWindow) ([]incidentPostgresCall, *incidentPostgresEvidence) {
	if route == nil || route.Coverage != "observed_only" || w == nil || w.End.Sub(w.Start) != api.AppHealthMetricsWindow || len(route.postgresCalls) == 0 {
		return nil, nil
	}
	signal := ""
	samples := 1
	switch route.Verdict {
	case "failing":
		lead, o := route.InvestigationLead, route.Observation
		if o == nil || !o.valid() || len(o.ServingDeploymentIDs) != 1 || !o.MetricsAsOf.Equal(w.End) || !o.failing() ||
			lead == nil || lead.Signal == nil || lead.Incomplete || lead.Mixed || lead.ExaminedCount != lead.SampleCount ||
			lead.SampleCount < 3 || lead.SampleCount > api.DebugRouteFailureSampleLimit ||
			lead.Signal.RequestCount <= lead.SampleCount/2 || lead.Signal.RequestCount > lead.ExaminedCount {
			return nil, nil
		}
		samples = lead.SampleCount
		switch lead.Signal.Code {
		case "database_timeout", "postgresql_timeout":
			signal = "database_timeout"
		case "database_error", "postgresql_error":
			signal = "database_error"
		default:
			return nil, nil
		}
		if pair := route.RequestComparison; pair != nil {
			if _, shared := pairedRouteSignalSummary(*lead.Signal, pair); shared || pair.Truncated {
				return nil, nil
			}
			// The representative can differ from the failure paired to a
			// verified 2xx. Its PostgreSQL errors still weaken specificity.
			for _, dep := range pair.Dependencies {
				if (dep.Kind == "postgresql" || dep.Kind == "managed_postgres") &&
					dep.Successful != nil && "database_"+dep.Successful.Outcome == signal {
					return nil, nil
				}
			}
		}
	case "regressed":
		if route.Latency == nil || matchedPostgresLatency(route.Latency) == nil || !route.Latency.Current.WindowEnd.Equal(w.End) {
			return nil, nil
		}
	default:
		return nil, nil
	}
	seen := map[int]bool{}
	var calls []incidentPostgresCall
	for _, c := range route.postgresCalls {
		if c.signal == signal && c.sample >= 0 && c.sample < samples && c.start.Before(c.end) && !c.start.Before(w.Start) && !c.end.After(w.End) {
			calls = append(calls, c)
			seen[c.sample] = true
		}
	}
	if len(seen) <= samples/2 {
		return nil, nil
	}
	return calls, &incidentPostgresEvidence{Status: "inconclusive", Reason: "binding_unverified", SampleCount: samples, TimedRequests: len(seen)}
}

// Reuse the incident's verified identities and the native page validator.
// A partial list or multiple bindings cannot select a database by elimination.
func (m *management) incidentPostgresBinding(ctx context.Context, out *scopedIncidentBundle, a appArgs) (api.AppResourceInventoryBinding, bool) {
	const limit = 2
	page, err := m.client.GetAppResourceInventory(ctx, a.App, "databases", a.Environment, limit, 0)
	project := ""
	if a.Environment != "" {
		project = out.ProjectID
	}
	if err != nil || !validResourcePage(page, out.AppID, project, out.EnvironmentID, out.Scope, "databases", limit, 0) ||
		page.HasMore || len(page.Items) != 1 {
		return api.AppResourceInventoryBinding{}, false
	}
	b := *page.Items[0].Binding
	return b, b.State == "ready" && !b.RotationPending && dbqueryerrors.ValidID(b.ID) && dbqueryerrors.ValidID(b.DatabaseID)
}

func (m *management) captureIncidentPostgres(ctx context.Context, out *scopedIncidentBundle, a appArgs) func(context.Context) *incidentPostgresEvidence {
	allowed := func(ctx context.Context) bool {
		return m.toolNames[postgresIncidentTool] && m.hasCapability(api.ScopeManagedPostgresRead) && m.toolListedForContext(ctx, postgresIncidentTool) && m.requestReadAllowed(a.App, out.AppID)
	}
	if !allowed(ctx) {
		return nil
	}
	calls, p := postgresCandidate(out.Route, out.RequestWindow)
	if p == nil {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	binding, ok := m.incidentPostgresBinding(readCtx, out, a)
	if !ok {
		return func(context.Context) *incidentPostgresEvidence { return p }
	}
	window := api.ManagedPostgresErrorHistoryWindow{DatabaseID: binding.DatabaseID, Binding: binding.ID, From: out.RequestWindow.Start, Until: out.RequestWindow.End}
	history, err := m.client.GetManagedPostgresErrorHistoryBetween(readCtx, m.client.ProjectOrganization(), window, "", dbqueryerrors.MaxResultLimit)
	p.Reason = "history_unavailable"
	if err == nil {
		p.correlate(window, history, calls)
	}
	// Re-read the binding before exposing evidence. The caller also rechecks the
	// app and immutable environment after this read, including on compact replies.
	return func(ctx context.Context) *incidentPostgresEvidence {
		if !allowed(ctx) {
			return nil
		}
		if err != nil {
			return p
		}
		verifyCtx, stop := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
		defer stop()
		current, ok := m.incidentPostgresBinding(verifyCtx, out, a)
		if !ok || current != binding {
			return &incidentPostgresEvidence{Status: "inconclusive", Reason: "binding_changed"}
		}
		if p.Status == "correlated" || p.Reason == "single_request_overlap" {
			args := map[string]any{"app": a.App, "database": binding.DatabaseID}
			if a.Environment != "" {
				args["project"], args["environment"] = a.Project, a.Environment
			}
			if m.opts.AllowedApps == nil {
				args["live_pressure"] = true
			}
			p.next = &Recovery{Tool: postgresIncidentTool, Action: "inspect", Arguments: args, Toolsets: []string{ToolsetDiagnose}}
		}
		return p
	}
}

// Events are attributable to a binding, not a route. Ignore events that
// overlap multiple requests and count each sampled request only once per class.
func (p *incidentPostgresEvidence) correlate(w api.ManagedPostgresErrorHistoryWindow, h api.ManagedPostgresErrorHistory, calls []incidentPostgresCall) {
	if !h.Enabled || h.DatabaseID != w.DatabaseID || h.RetentionStatus != "retained" || !h.Since.Equal(w.From) ||
		h.Until == nil || !h.Until.Equal(w.Until) || h.HasMore || h.Events == nil || len(h.Events) > dbqueryerrors.MaxResultLimit {
		return
	}
	for _, e := range h.Events {
		if e.BindingID != w.Binding || e.ObservedAt.Before(w.From) || !e.ObservedAt.Before(w.Until) || !dbqueryerrors.ValidSQLState(e.SQLState) || !dbqueryerrors.ValidSeverity(e.Severity) {
			return
		}
	}
	connections, locks := map[int]bool{}, map[int]bool{}
	for _, e := range h.Events {
		var matches map[int]bool
		switch e.SQLState {
		case "53300":
			p.ConnectionErrors++
			matches = connections
		case "40P01", "55P03":
			p.LockErrors++
			matches = locks
		default:
			continue
		}
		sample := -1
		for _, c := range calls {
			if e.ObservedAt.Before(c.start) || e.ObservedAt.After(c.end) {
				continue
			}
			if sample >= 0 && sample != c.sample {
				sample = -1
				break
			}
			sample = c.sample
		}
		if sample >= 0 {
			matches[sample] = true
		}
	}
	p.ConnectionMatches, p.LockMatches = len(connections), len(locks)
	switch {
	case p.ConnectionErrors+p.LockErrors == 0:
		p.Reason = "no_pressure_errors"
	case p.ConnectionMatches+p.LockMatches == 0:
		p.Reason = "no_unique_overlap"
	case p.ConnectionMatches > 0 && p.LockMatches > 0:
		p.Reason = "competing_signals"
	case p.SampleCount == 1:
		p.Reason = "single_request_overlap"
	case p.ConnectionMatches > p.SampleCount/2:
		p.Status, p.Reason = "correlated", "postgresql_connection_limit"
	case p.LockMatches > p.SampleCount/2:
		p.Status, p.Reason = "correlated", "postgresql_lock_contention"
	default:
		p.Reason = "insufficient_overlap"
	}
}

func (d *incidentDiagnosis) assessPostgres(p *incidentPostgresEvidence) {
	d.Evidence = append(d.Evidence, "/route/postgres", "/request_window")
	if p.Status != "correlated" || d.Status != "hypothesis" {
		switch p.Reason {
		case "single_request_overlap":
			d.Limitations = append(d.Limitations, "A PostgreSQL error overlapped one slow call. One request cannot explain route-wide latency.")
			if p.next != nil {
				d.Next = p.next
			}
		case "no_unique_overlap", "insufficient_overlap":
			d.Counterevidence = append(d.Counterevidence, "Database errors did not uniquely overlap a majority of sampled requests.")
		case "competing_signals":
			d.Counterevidence = append(d.Counterevidence, "Both connection-limit and lock errors overlapped samples. The evidence does not isolate one cause.")
		case "no_pressure_errors":
			d.Counterevidence = append(d.Counterevidence, "Retained PostgreSQL history showed no connection-limit or lock errors. It cannot rule out transient pressure.")
		default:
			d.Limitations = append(d.Limitations, "A complete PostgreSQL error window for one stable binding could not be verified.")
		}
		return
	}
	if d.Hypothesis == "postgresql_driver_change" {
		d.Counterevidence = append(d.Counterevidence, "A PostgreSQL driver change also coincided with the regression. Review the release diff before choosing a remedy.")
	}
	matches, kind := p.ConnectionMatches, "connection-limit"
	if p.Reason == "postgresql_lock_contention" {
		matches, kind = p.LockMatches, "lock"
	}
	d.Hypothesis, d.Confidence = p.Reason, "moderate"
	d.Summary = fmt.Sprintf("PostgreSQL %s errors on the bound database overlapped failing calls in %d of %d sampled requests. Inspect the bound database.", kind, matches, p.SampleCount)
	d.Limitations = append(d.Limitations, "The binding can serve other routes. Timing cannot prove request identity or causation. Current pressure is a separate observation.")
	if p.next != nil {
		d.Next = p.next
	}
}
