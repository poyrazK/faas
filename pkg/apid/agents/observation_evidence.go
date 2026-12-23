// adr: 20261216063414
package agents

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/logsearch"
	"github.com/onebox-faas/faas/pkg/apid/selectedtrace"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/state"
)

// Project only bounded customer evidence. In particular backend errors,
// raw headers, trace routes and arbitrary structured fields stay out.
func healthEvidence(a api.AppHealthResponse) map[string]any {
	ids := a.ServingDeploymentIDs
	return map[string]any{"status": a.Status, "phase": a.Phase, "as_of": a.EvaluatedAt, "scope": a.Scope,
		"triage": a.CurrentTriage(time.Now()).Code, "capacity": a.Capacity, "latest_deployment_id": a.LatestDeploymentID,
		"serving": ids[:min(len(ids), 4)], "more_serving": len(ids) > 4}
}

func pagedObservationItems(items []map[string]any, offset int, more bool) map[string]any {
	out := map[string]any{"items": items}
	if more {
		out["next_offset"] = offset + len(items)
	}
	return out
}

func (o *Observations) metrics(ctx context.Context, app state.App, window string, resources bool) map[string]any {
	if window == "" {
		window = appmetrics.DefaultRange
	}
	m, source := o.Metrics(ctx, app.ID, window)
	result := map[string]any{"range": window, "available": source == appmetrics.SourcePrometheus}
	if source == appmetrics.SourcePrometheus {
		result["requests"] = m.RequestCount
		result["error_rate_pct"] = m.ErrorRatePct
		result["latency_p50_ms"] = m.LatencyP50MS
		result["latency_p95_ms"] = m.LatencyP95MS
		result["latency_p99_ms"] = m.LatencyP99MS
		result["cold_start_pct"] = m.ColdStartPct
		result["queue_depth"] = m.QueueDepth
		result["as_of"] = m.AsOf
	}
	if resources && o.Resources != nil {
		if samples := o.Resources(ctx, app.ID); len(samples) > 0 {
			result["recent_instance_samples"] = samples[:min(len(samples), 3)]
			result["more_samples"] = len(samples) > 3
		}
	}
	return result
}

func productionRelease(d state.Deployment, app string) bool {
	return d.AppID == app && (d.Scope == "" || d.Scope == api.DefaultEnvScope)
}

func (o *Observations) release(ctx context.Context, acct state.Account, app state.App, id string, diagnose bool) (any, error) {
	d, err := o.Store.DeploymentByID(ctx, id)
	if err != nil || d.ID != id || !productionRelease(d, app.ID) {
		return nil, state.ErrNotFound
	}
	out := map[string]any{"deployment_id": id, "status": d.Status, "revision": d.Revision, "rollout": d.RolloutState, "traffic_percent": d.TrafficPercent}
	if o.Previous != nil {
		prev, err := o.Previous(ctx, app.ID, d)
		if err != nil {
			return nil, err
		}
		if prev != nil && prev.ID != d.ID && productionRelease(*prev, app.ID) {
			out["previous_served_id"] = prev.ID
			out["previous_revision"] = prev.Revision
			changes := []string{}
			for _, v := range []struct {
				field   string
				changed bool
			}{
				{"commit", prev.CommitSHA != d.CommitSHA}, {"source", prev.SourceSHA256 != d.SourceSHA256},
				{"image", prev.ImageDigest != d.ImageDigest}, {"kind", prev.Kind != d.Kind},
				{"min_instances", prev.MinInstances != d.MinInstances}, {"traffic_percent", prev.TrafficPercent != d.TrafficPercent},
			} {
				if v.changed {
					changes = append(changes, v.field)
				}
			}
			out["changed_fields"] = changes
		}
	}
	if diagnose {
		a := o.Health(ctx, acct, app)
		out["health"] = healthEvidence(a)
		serving := slices.Contains(a.ServingDeploymentIDs, d.ID)
		out["serving_now"] = serving
		switch {
		case serving:
			out["next"] = "Compare this serving revision with its previous release and inspect request errors."
		case d.Status == state.DeployFailed:
			out["next"] = "Inspect build and deployment logs. The failed release is not serving traffic."
		default:
			out["next"] = "Check the active release before attributing current symptoms to this deployment."
		}
	}
	return out, nil
}

func (o *Observations) logs(ctx context.Context, app state.App, a observationArgs) (any, error) {
	since := a["since"]
	if since == "" {
		since = "15m"
	}
	q := url.Values{"q": {a["query"]}, "since": {since}, "deployment_id": {a["deployment_id"]}, "level": {a["level"]}, "source": {a["source"]}, "limit": {"3"}}
	filter, problem := logsearch.ParseFilter(q, time.Now().UTC(), 24*time.Hour, false)
	if problem != nil {
		return nil, state.ErrInvalidArgument
	}
	filter.AccountID, filter.AppID = app.AccountID, app.ID
	events, more, err := o.Logs().ListLogEvents(ctx, filter)
	if err != nil {
		return nil, err
	}
	redactor := redact.New(160)
	items := []any{}
	for _, e := range events[:min(len(events), 3)] {
		if e.AccountID != app.AccountID || e.AppID != app.ID {
			return nil, state.ErrNotFound
		}
		snippet, _ := redactor.Apply(e.Message)
		item := map[string]any{"source": e.Source, "time": e.OccurredAt, "level": e.Level, "message": snippet}
		if api.ValidTraceID(e.TraceID) {
			item["trace_id"] = e.TraceID
		}
		if e.Status > 0 {
			item["status"] = e.Status
		}
		items = append(items, item)
	}
	return map[string]any{"events": items, "more": more || len(events) > 3, "untrusted": true}, nil
}

type issueReader interface {
	ListIssues(context.Context, string, state.IssueListFilter, state.IssueCursor) (api.ListIssuesResponse, error)
}

func (o *Observations) issues(ctx context.Context, app state.App) (any, error) {
	f := state.IssueListFilter{State: "open"}
	page, err := o.Store.(issueReader).ListIssues(ctx, app.ID, f, state.IssueCursor{})
	if err != nil {
		return nil, err
	}
	items := []any{}
	redactor := redact.New(120)
	for _, i := range page.Items[:min(len(page.Items), 4)] {
		if i.AppID != app.ID {
			return nil, state.ErrNotFound
		}
		title, _ := redactor.Apply(i.Title)
		items = append(items, map[string]any{"id": i.ID, "title": title, "events": i.EventCount, "regressions": i.RegressionCount, "last_seen": i.LastSeenAt})
	}
	return map[string]any{"issues": items, "more": page.NextCursor != "" || len(page.Items) > 4, "untrusted": true}, nil
}

type issueDetailReader interface {
	GetIssueDetail(context.Context, string, string, time.Time, time.Time, state.IssueDetailCursors) (api.IssueDetail, error)
}

// An inbox message holds 4 KiB, so the answer steps down until one fits.
var issueEvidenceTiers = []issues.EvidenceLimits{
	{Frames: 8, Causes: 2, CauseFrames: 2, Breadcrumbs: 3, LogLines: 6, Releases: 2, Routes: 3, MessageBytes: 400, FrameBytes: 160, StackBytes: 1200, LogLineBytes: 200},
	{Frames: 5, Causes: 1, CauseFrames: 1, LogLines: 4, Routes: 1, MessageBytes: 240, FrameBytes: 120, StackBytes: 600, LogLineBytes: 120},
	{Frames: 3, LogLines: 1, MessageBytes: 120, FrameBytes: 80, StackBytes: 240, LogLineBytes: 80},
}

type hostedIssueEvidence struct {
	issues.Evidence
	PreviousReleaseID string `json:"previous_release_id,omitempty"`
}

func (o *Observations) issue(ctx context.Context, app state.App, id string, retentionDays int, releases bool) (any, error) {
	store, ok := o.Store.(issueDetailReader)
	if !ok {
		return nil, state.ErrNotFound
	}
	until := time.Now().UTC()
	since := until.AddDate(0, 0, -retentionDays)
	d, err := store.GetIssueDetail(ctx, app.ID, id, since, until, state.IssueDetailCursors{})
	if err != nil {
		return nil, err
	}
	if d.Issue.AppID != app.ID {
		return nil, state.ErrNotFound
	}
	first, err := issues.FirstRelease(d, func(cursor string) (api.IssueDetail, error) {
		next, err := state.DecodeIssueCursor(cursor)
		if err != nil {
			return api.IssueDetail{}, err
		}
		return store.GetIssueDetail(ctx, app.ID, id, since, until, state.IssueDetailCursors{Releases: next})
	})
	if err != nil {
		return nil, err
	}
	previous := ""
	if releases && first != nil && o.Previous != nil {
		// The issue is worth answering without its baseline.
		previous, _ = o.previousReleaseID(ctx, app, first.DeploymentID)
	}
	var out evidenceTiers
	for _, limits := range issueEvidenceTiers {
		e := issues.BuildEvidence(d, first, limits)
		if previous == "" {
			e.Omitted = append(e.Omitted, "previous_release")
		}
		out = append(out, hostedIssueEvidence{Evidence: e, PreviousReleaseID: previous})
	}
	return out, nil
}

// previousReleaseID names the release that served before id in the same
// environment, or nothing when that history is gone.
func (o *Observations) previousReleaseID(ctx context.Context, app state.App, id string) (string, error) {
	d, err := o.Store.DeploymentByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) || err == nil && d.AppID != app.ID {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	prev, err := o.Previous(ctx, app.ID, d)
	if err != nil || prev == nil || prev.AppID != app.ID || prev.ID == d.ID {
		return "", err
	}
	bothProduction := state.ProductionDeploymentScope(prev.Scope) && state.ProductionDeploymentScope(d.Scope)
	if prev.Scope != d.Scope && !bothProduction {
		return "", nil
	}
	return prev.ID, nil
}

func (o *Observations) trace(ctx context.Context, app state.App, id string, retention int) (any, error) {
	selection := selectedtrace.Selection{TraceID: id, AppIDs: []string{app.ID}, Limit: 3}
	t, p := selectedtrace.Lookup(ctx, o.Store, o.Store.(state.SelectedTraceStore), app.AccountID, selection, retention)
	if p != nil {
		return nil, state.ErrNotFound
	}
	requests := []any{}
	for _, r := range t.Requests {
		requests = append(requests, map[string]any{"id": r.ID, "deployment_id": r.DeploymentID, "status": r.Status, "latency_ms": r.LatencyMS, "cold_boot": r.ColdBoot})
	}
	invocations := []any{}
	for _, v := range t.Invocations {
		invocations = append(invocations, map[string]any{"id": v.ID, "state": v.State, "attempts": v.Attempts})
	}
	return map[string]any{"trace_id": id, "requests": requests, "invocations": invocations, "partial": t.Partial,
		"more_requests": t.RequestsTruncated, "more_invocations": t.InvocationsTruncated}, nil
}
