package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/logsearch"
	"github.com/onebox-faas/faas/pkg/apid/wakehistory"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var accountTraceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// accountTraceLookup is the durable tenant-scoped read behind `gregale trace`.
// Request evidence remains retention-bound per app; durable invocation rows
// are joined from the indexed invocation envelope so a trace can be followed
// even when no request-telemetry row was retained for one of the hops.
func (s *server) accountTraceLookup(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("debugger", acct.Plan))
		return
	}
	traceID := r.PathValue("trace_id")
	if !accountTraceIDPattern.MatchString(traceID) || traceID == "00000000000000000000000000000000" {
		api.WriteProblem(w, api.ErrValidation("trace id must be 32 lowercase hexadecimal characters"))
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			api.WriteProblem(w, api.ErrValidation("limit must be an integer between 1 and 500"))
			return
		}
		limit = n
	}

	// Every source below is read for these apps only, so a company app the
	// caller may no longer see contributes no invocation, log or request.
	apps, err := s.store.ListApps(r.Context(), acct.ID)
	if err == nil {
		apps, err = appaccess.VisibleApps(r, s.store, actorAccount(r, acct), apps)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list apps for trace lookup"))
		return
	}
	appSlugs := make(map[string]string, len(apps))
	for _, app := range apps {
		appSlugs[app.ID] = app.Slug
	}

	// Rows are stored under each app's own account (its creator for an
	// organization app), so reading them under the caller's id alone hid a
	// teammate's organization apps from the lookup (Observe audit
	// 2026-11-21, finding 17). Read under every owner of the visible apps.
	owners := traceOwnerAccounts(acct.ID, apps)
	var invocationRows []state.Invocation
	for _, owner := range owners {
		rows, err := s.store.ListInvocationsByTraceID(r.Context(), owner, traceID, limit)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("list trace invocations"))
			return
		}
		invocationRows = append(invocationRows, rows...)
	}
	if len(invocationRows) > limit {
		sort.SliceStable(invocationRows, func(i, j int) bool { return invocationRows[i].CreatedAt.After(invocationRows[j].CreatedAt) })
		invocationRows = invocationRows[:limit]
	}
	result := api.AccountTraceLookupResponse{
		TraceID:     traceID,
		GeneratedAt: time.Now().UTC(),
		Limit:       limit,
		Matches:     make([]api.AccountTraceMatch, 0),
		Invocations: make([]api.AccountTraceInvocation, 0, len(invocationRows)),
		Logs:        make([]api.LogQueryEvent, 0),
		Spans:       make([]api.DebugTelemetrySpan, 0),
		Errors:      make([]api.AccountTraceLookupError, 0),
	}
	for _, inv := range invocationRows {
		app, ok := appSlugs[inv.AppID]
		if !ok {
			continue
		}
		var headers map[string]string
		if len(inv.Headers) > 0 {
			_ = json.Unmarshal(inv.Headers, &headers)
		}
		item := api.AccountTraceInvocation{
			App:       app,
			ID:        inv.ID,
			Source:    string(inv.Source),
			QueueName: inv.QueueName,
			State:     string(inv.State),
			Attempts:  inv.Attempts,
			CreatedAt: inv.CreatedAt.UTC().Format(time.RFC3339Nano),
		}
		if inv.CompletedAt != nil {
			item.CompletedAt = inv.CompletedAt.UTC().Format(time.RFC3339Nano)
		}
		if inv.ReceivedAt != nil {
			item.StartedAt = inv.ReceivedAt.UTC().Format(time.RFC3339Nano)
		}
		if headers != nil {
			item.Traceparent = headers["traceparent"]
		}
		result.Invocations = append(result.Invocations, item)
	}

	now := result.GeneratedAt
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	logLimit := limit
	if logLimit > state.MaxLogEventPage {
		logLimit = state.MaxLogEventPage
	}
	for _, owner := range owners {
		s.addAccountTraceEvidence(r.Context(), owner, appsOwnedBy(apps, owner, acct.ID), traceID, now.Add(-retention), now, logLimit, &result)
	}
	sort.SliceStable(result.Logs, func(i, j int) bool {
		left, leftErr := time.Parse(time.RFC3339Nano, result.Logs[i].Timestamp)
		right, rightErr := time.Parse(time.RFC3339Nano, result.Logs[j].Timestamp)
		if leftErr == nil && rightErr == nil && !left.Equal(right) {
			return left.After(right)
		}
		return result.Logs[i].ID > result.Logs[j].ID
	})
	if len(result.Logs) > logLimit {
		result.LogsTruncated = true
		result.Logs = result.Logs[:logLimit]
	}
	sort.Slice(result.Matches, func(i, j int) bool { return result.Matches[i].App < result.Matches[j].App })
	sort.SliceStable(result.Spans, func(i, j int) bool {
		if result.Spans[i].DurationNanos != result.Spans[j].DurationNanos {
			return result.Spans[i].DurationNanos > result.Spans[j].DurationNanos
		}
		return result.Spans[i].SpanID < result.Spans[j].SpanID
	})

	s.addAccountTraceAgentRuns(r.Context(), acct.ID, &result)
	if len(result.Matches) == 0 && len(result.Invocations) == 0 && len(result.Logs) == 0 && len(result.AgentRuns) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "trace not found; a request's trace can take about a minute to appear, so retry shortly if the request was just made"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// addAccountTraceAgentRuns attaches the account's hosted agent runs of the
// trace: the run it belongs to, and the runs its requests started.
func (s *server) addAccountTraceAgentRuns(ctx context.Context, accountID string, result *api.AccountTraceLookupResponse) {
	if s.agentAPI == nil || s.agentAPI.Store == nil {
		return
	}
	runs, err := s.agentAPI.RunsOfTrace(ctx, accountID, result.TraceID)
	if err != nil {
		s.log.WarnContext(ctx, "account trace: agent runs", "err", err)
		result.Partial = true
		result.Errors = append(result.Errors, api.AccountTraceLookupError{Detail: "agent runs unavailable"})
		return
	}
	result.AgentRuns = runs
}

// addAccountTraceEvidence attaches the retained HTTP logs and request
// telemetry for traceID across every app of the account, one account-scoped
// read each. production-us hunt #7: the per-app loop this replaces cost two
// round trips per app; at 71 apps it ran past apid's 5 s request budget and
// every app after the deadline came back "unavailable", so `gregale trace`
// and `gregale logs --trace` exited partial.
func (s *server) addAccountTraceEvidence(ctx context.Context, accountID string, apps []state.App, traceID string, since, until time.Time, logLimit int, result *api.AccountTraceLookupResponse) {
	appSlugs := make(map[string]string, len(apps))
	appIDs := make([]string, 0, len(apps))
	for _, app := range apps {
		appSlugs[app.ID] = app.Slug
		appIDs = append(appIDs, app.ID)
	}
	logEvents, hasMoreLogs, err := s.logEvents().ListAccountTraceLogEvents(ctx, state.AccountTraceLogFilter{
		AccountID: accountID, AppIDs: appIDs, TraceID: traceID,
		Source: state.LogEventSourceHTTP, Since: since, Until: until, Limit: logLimit,
	})
	if err != nil {
		result.Partial = true
		result.Errors = append(result.Errors, api.AccountTraceLookupError{Detail: "HTTP log events unavailable"})
	} else {
		result.LogsTruncated = result.LogsTruncated || hasMoreLogs
		for _, event := range logEvents {
			result.Logs = append(result.Logs, logsearch.QueryEvent(appSlugs[event.AppID], event))
		}
	}

	rows, err := s.store.ListRequestTelemetryByAccountTrace(ctx, sqlc.ListRequestTelemetryByAccountTraceParams{
		AccountID:     stringToPgUUID(accountID),
		TraceID:       traceID,
		ReceivedFrom:  pgtype.Timestamptz{Time: since, Valid: true},
		ReceivedUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		result.Partial = true
		result.Errors = append(result.Errors, api.AccountTraceLookupError{Detail: "request telemetry unavailable"})
		return
	}
	seenSpans := make(map[string]struct{})
	for _, span := range result.Spans {
		if span.SpanID != "" {
			seenSpans[span.SpanID] = struct{}{}
		}
	}
	// Evidence is read once per owner account; this read's matches start here.
	firstMatch := len(result.Matches)
	var wakeRequests []wakehistory.TraceRequest
	for _, row := range rows {
		appID := uuidFromPg(row.AppID)
		slug, ok := appSlugs[appID]
		if !ok {
			continue // retained rows of a deleted app stay out of the trace
		}
		match := api.AccountTraceMatch{App: slug, Request: debugTelemetryGetRowToItem(accountTraceTelemetryRow(row))}
		wakeRequests = append(wakeRequests, wakehistory.TraceRequest{
			AppID: appID, WakeID: match.Request.WakeID, ColdBoot: row.ColdBoot, ReceivedAt: row.ReceivedAt.Time, LatencyMS: int(row.LatencyMs),
		})
		result.Matches = append(result.Matches, match)
		spans, truncated := parseDebugEvidenceSpans(row.SpansSummary)
		result.SpansTruncated = result.SpansTruncated || truncated
		for _, span := range spans {
			if span.SpanID != "" {
				if _, exists := seenSpans[span.SpanID]; exists {
					continue
				}
				seenSpans[span.SpanID] = struct{}{}
			}
			result.Spans = append(result.Spans, span)
		}
	}
	// How each matched request's app was woken, so a hop's latency can be
	// read as restore (or thaw) plus everything else.
	wakes, err := wakehistory.TraceWakes(ctx, s.store, wakeRequests)
	if err != nil {
		result.Partial = true
		result.Errors = append(result.Errors, api.AccountTraceLookupError{Detail: "wake history unavailable"})
		return
	}
	for i, wake := range wakes {
		result.Matches[firstMatch+i].Wake = wake
	}
}

// accountTraceTelemetryRow reuses the per-app debugger projection for an
// account-wide trace row; the two queries select the same columns.
func accountTraceTelemetryRow(row sqlc.ListRequestTelemetryByAccountTraceRow) sqlc.GetRequestTelemetryByAppAndIdentifierRow {
	return sqlc.GetRequestTelemetryByAppAndIdentifierRow{
		ID: row.ID, DeploymentID: row.DeploymentID, Route: row.Route, Method: row.Method,
		Status: row.Status, LatencyMs: row.LatencyMs, Count: row.Count, ColdBoot: row.ColdBoot,
		TraceID: row.TraceID, ReceivedAt: row.ReceivedAt, SpansSummary: row.SpansSummary,
		WakeID: row.WakeID, InstanceID: row.InstanceID, GuestDurationMs: row.GuestDurationMs, TraceInferred: row.TraceInferred,
		GuestRuntime: row.GuestRuntime, GuestOutcome: row.GuestOutcome, GuestErrorClass: row.GuestErrorClass,
		ConsumerID: row.ConsumerID, NodeID: row.NodeID, Region: row.Region, CommitSha: row.CommitSha,
		DeploymentTag: row.DeploymentTag, DeploymentCreatedAt: row.DeploymentCreatedAt, ImageDigest: row.ImageDigest,
	}
}

// traceOwnerAccounts is the caller's account plus each visible app's own
// account, deduplicated, in a stable order. request_telemetry, log_events and
// invocations keep an app's rows under app.AccountID.
func traceOwnerAccounts(callerID string, apps []state.App) []string {
	out := []string{callerID}
	seen := map[string]bool{callerID: true}
	for _, app := range apps {
		if app.AccountID != "" && !seen[app.AccountID] {
			seen[app.AccountID] = true
			out = append(out, app.AccountID)
		}
	}
	return out
}

// appsOwnedBy returns the apps whose rows are stored under owner. The
// caller's own read also covers apps without a recorded account.
func appsOwnedBy(apps []state.App, owner, callerID string) []state.App {
	var out []state.App
	for _, app := range apps {
		if app.AccountID == owner || (app.AccountID == "" && owner == callerID) {
			out = append(out, app)
		}
	}
	return out
}
