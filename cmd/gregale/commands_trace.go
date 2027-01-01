package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const traceUsage = "usage: gregale debug trace <trace-id|request-id> [--app <slug>] [--watch] [--interval <DURATION>] [--timeout <DURATION>]"

const (
	defaultTraceWatchInterval = time.Second
	defaultTraceWatchTimeout  = 5 * time.Minute
	traceWatchRetryBase       = 250 * time.Millisecond
	traceWatchRetryMax        = 5 * time.Second
)

type traceWatchOptions struct {
	// app names the app a request id belongs to; request ids are per app,
	// trace ids are account-wide. Empty falls back to the linked app.
	app      string
	watch    bool
	interval time.Duration
	timeout  time.Duration
}

// cmdTrace locates one W3C trace id through the durable account-scoped trace
// index. The API joins retained request evidence with all durable invocation
// lifecycle rows so the CLI can show cross-service propagation without app
// fan-out.
//
// The argument may also be an x-faas-request-id (what a 5xx response and the
// access log show). Request ids have the same 32-hex shape as trace ids, so a
// 32-hex argument is looked up as a trace first; when no trace has that id it
// is resolved as a request of the app (--app, else the linked app) to the
// request's trace. A request with no trace id, or whose trace is no longer
// indexed, renders its own evidence instead of failing.
func cmdTrace(args []string) int {
	if hasTraceHelp(args) {
		PrintUsage(osStderr, traceUsage, "trace")
		return 0
	}
	id, options, err := parseTraceArgs(args)
	if err != nil {
		PrintUsage(osStderr, traceUsage, "trace")
		_, _ = fmt.Fprintf(osStderr, "trace: %s\n", err)
		return 1
	}
	// Prod hunt r39: `trace list` looked up a request named "list" and
	// answered "request telemetry not found".
	if id == "list" || id == "ls" {
		return printErr("trace takes one id", errors.New("`gregale debug trace` looks up one trace or request ID; to find recent requests and their IDs run gregale logs --source http"))
	}
	if lower := strings.ToLower(id); validTraceID(lower) {
		id = lower
	}
	if strings.Trim(id, "0") == "" {
		return printErr("Invalid trace id", errors.New("trace id must be 32 hexadecimal characters and not all zeros"))
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if validTraceID(id) {
		// Without --app a watched id is a trace id; the watch loop owns its
		// retries and first render.
		if options.watch && options.app == "" {
			return watchTrace(ctx, client, id, options)
		}
		result, err := client.GetAccountTrace(ctx, id)
		if apiErrorStatus(err) != 404 {
			if err != nil {
				return printErr("Could not look up trace", err)
			}
			if options.watch {
				return watchTrace(ctx, client, id, options)
			}
			return renderTraceResult(id, result)
		}
		// No such trace: request ids share the 32-hex shape.
		slug, slugErr := resolveAppFlagOrContext(options.app)
		if slugErr != nil {
			return printErr("Trace not found", fmt.Errorf("no retained trace has id %s; if it is a request id, pass --app <slug> or run in a linked directory. %s", id, traceIngestHint))
		}
		ref, evidence, reqErr := resolveTraceRequest(ctx, client, slug, id)
		if apiErrorStatus(reqErr) == 404 {
			return printErr("Not found", fmt.Errorf("no retained trace %s, and no retained request %s on %s. %s", id, id, slug, traceIngestHint))
		}
		if reqErr != nil {
			return printErr("Could not find request "+id+" on "+slug, reqErr)
		}
		return traceFromRequest(ctx, client, ref, evidence, options)
	}
	slug, err := resolveAppFlagOrContext(options.app)
	if err != nil {
		return printErr("Request ids belong to one app", fmt.Errorf("pass --app <slug> or run in a linked directory: %w", err))
	}
	ref, evidence, err := resolveTraceRequest(ctx, client, slug, id)
	if apiErrorStatus(err) == 404 {
		err = fmt.Errorf("%w. %s", err, traceIngestHint)
	}
	if err != nil {
		return printErr("Could not find request "+id+" on "+slug, err)
	}
	return traceFromRequest(ctx, client, ref, evidence, options)
}

// traceIngestHint covers the gap between a request and its telemetry: a
// lookup right after the request answers 404 although nothing is wrong.
const traceIngestHint = "A request made in the last minute may not be indexed yet; try again shortly"

// traceFromRequest follows a resolved request to its trace, or shows the
// request's own evidence when there is no trace to follow. --watch and the
// exit codes behave as for a trace id.
func traceFromRequest(ctx context.Context, client *Client, ref traceRequestRef, evidence api.DebugRequestEvidenceResponse, options traceWatchOptions) int {
	if ref.TraceID == "" {
		return renderTraceRequestOnly(ref, evidence, "the request carries no trace id")
	}
	result, err := client.GetAccountTrace(ctx, ref.TraceID)
	if apiErrorStatus(err) == 404 {
		return renderTraceRequestOnly(ref, evidence, "its trace is no longer indexed")
	}
	if err != nil {
		return printErr("Could not look up trace", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "Request %s on %s belongs to trace %s\n", ref.RequestID, ref.App, ref.TraceID)
	}
	if options.watch {
		return watchTrace(ctx, client, ref.TraceID, options)
	}
	if !jsonOutput {
		return renderTraceResult(ref.TraceID, result)
	}
	if code := jsonOut(writeJSON(traceByRequestOutput{ResolvedFrom: &ref, AccountTraceLookupResponse: result})); code != 0 {
		return code
	}
	// Same rule as renderTraceResult's JSON branch.
	if traceEmpty(result) {
		return 1
	}
	return 0
}

func hasTraceHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func parseTraceArgs(args []string) (string, traceWatchOptions, error) {
	options := traceWatchOptions{
		interval: defaultTraceWatchInterval,
		timeout:  defaultTraceWatchTimeout,
	}
	var traceID string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--watch":
			options.watch = true
		case arg == "--app" || strings.HasPrefix(arg, "--app="):
			value, next, err := traceStringFlagValue(args, i, "--app")
			if err != nil {
				return "", traceWatchOptions{}, err
			}
			i = next
			options.app = value
		case arg == "--interval" || strings.HasPrefix(arg, "--interval="):
			value, next, err := traceFlagValue(args, i, "--interval")
			if err != nil {
				return "", traceWatchOptions{}, err
			}
			i = next
			options.interval, err = time.ParseDuration(value)
			if err != nil || options.interval <= 0 {
				return "", traceWatchOptions{}, fmt.Errorf("--interval must be a positive duration")
			}
		case arg == "--timeout" || strings.HasPrefix(arg, "--timeout="):
			value, next, err := traceFlagValue(args, i, "--timeout")
			if err != nil {
				return "", traceWatchOptions{}, err
			}
			i = next
			options.timeout, err = time.ParseDuration(value)
			if err != nil || options.timeout <= 0 {
				return "", traceWatchOptions{}, fmt.Errorf("--timeout must be a positive duration")
			}
		case strings.HasPrefix(arg, "-"):
			return "", traceWatchOptions{}, fmt.Errorf("unknown flag %q", arg)
		case traceID == "":
			traceID = strings.TrimSpace(arg)
		default:
			return "", traceWatchOptions{}, fmt.Errorf("expected one trace id")
		}
	}
	if traceID == "" {
		return "", traceWatchOptions{}, fmt.Errorf("trace id is required")
	}
	return traceID, options, nil
}

// traceRequestRef records how a request id was resolved to a trace.
type traceRequestRef struct {
	App       string `json:"app"`
	RequestID string `json:"request_id"`
	TraceID   string `json:"trace_id,omitempty"`
}

// traceByRequestOutput is the --json shape when the argument was a request
// id: the account trace envelope plus how it was found.
type traceByRequestOutput struct {
	ResolvedFrom *traceRequestRef `json:"resolved_from,omitempty"`
	api.AccountTraceLookupResponse
}

// traceRequestOnlyOutput is the --json shape when a request id has no trace
// to follow: its retained evidence alone.
type traceRequestOnlyOutput struct {
	ResolvedFrom   traceRequestRef               `json:"resolved_from"`
	Note           string                        `json:"note"`
	Request        api.DebugTelemetryRequestItem `json:"request"`
	Spans          []api.DebugTelemetrySpan      `json:"spans"`
	SpansTruncated bool                          `json:"spans_truncated"`
}

// resolveTraceRequest maps a request id to its app's retained evidence and
// the request's trace id, if it has a valid one.
func resolveTraceRequest(ctx context.Context, client *Client, slug, requestID string) (traceRequestRef, api.DebugRequestEvidenceResponse, error) {
	evidence, err := client.GetAppDebugRequestEvidence(ctx, slug, requestID)
	if err != nil {
		return traceRequestRef{}, api.DebugRequestEvidenceResponse{}, err
	}
	ref := traceRequestRef{App: slug, RequestID: requestID, TraceID: strings.ToLower(debugRequestTraceID(evidence.Request))}
	if evidence.Request.RequestID != "" {
		ref.RequestID = evidence.Request.RequestID
	}
	if !validTraceID(ref.TraceID) {
		ref.TraceID = ""
	}
	return ref, evidence, nil
}

func renderTraceRequestOnly(ref traceRequestRef, evidence api.DebugRequestEvidenceResponse, why string) int {
	note := "showing the request's own evidence: " + why
	if jsonOutput {
		return jsonOut(writeJSON(traceRequestOnlyOutput{
			ResolvedFrom:   ref,
			Note:           note,
			Request:        evidence.Request,
			Spans:          evidence.Spans,
			SpansTruncated: evidence.SpansTruncated,
		}))
	}
	_, _ = fmt.Fprintf(osStdout, "Request %s on %s: %s.\n", ref.RequestID, ref.App, note)
	renderDebugRequestTrace(osStdout, evidence)
	_, _ = fmt.Fprintf(osStdout, "Root cause and next steps: %s debug requests explain %s %s\n", recoveryCLI(), ref.App, ref.RequestID)
	return 0
}

func apiErrorStatus(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.Status
	}
	return 0
}

func traceStringFlagValue(args []string, index int, name string) (string, int, error) {
	arg := args[index]
	if strings.HasPrefix(arg, name+"=") {
		value := strings.TrimPrefix(arg, name+"=")
		if value == "" {
			return "", index, fmt.Errorf("%s requires a value", name)
		}
		return value, index, nil
	}
	if index+1 >= len(args) || strings.HasPrefix(args[index+1], "-") {
		return "", index, fmt.Errorf("%s requires a value", name)
	}
	return args[index+1], index + 1, nil
}

func traceFlagValue(args []string, index int, name string) (string, int, error) {
	arg := args[index]
	if strings.HasPrefix(arg, name+"=") {
		value := strings.TrimPrefix(arg, name+"=")
		if value == "" {
			return "", index, fmt.Errorf("%s requires a duration", name)
		}
		return value, index, nil
	}
	if index+1 >= len(args) || strings.HasPrefix(args[index+1], "-") {
		return "", index, fmt.Errorf("%s requires a duration", name)
	}
	return args[index+1], index + 1, nil
}

func watchTrace(ctx context.Context, client *Client, traceID string, options traceWatchOptions) int {
	watchCtx, cancel := context.WithTimeout(ctx, options.timeout)
	defer cancel()

	var previous string
	retryAttempt := 0
	for {
		result, err := client.GetAccountTrace(watchCtx, traceID)
		if err != nil {
			if watchCtx.Err() != nil {
				_, _ = fmt.Fprintf(osStderr, "Trace %s watch timed out after %s.\n", traceID, options.timeout)
				return 3
			}
			if !traceWatchRetryableError(err) {
				return printErr("Could not look up trace", err)
			}
			retryAttempt++
			delay := traceWatchRetryDelay(retryAttempt, traceWatchRetryAfter(err))
			if !jsonOutput {
				_, _ = fmt.Fprintf(osStderr, "trace %s: temporary lookup failure; retrying in %s\n", traceID, delay)
			}
			if !waitTraceWatch(watchCtx, delay) {
				_, _ = fmt.Fprintf(osStderr, "Trace %s watch timed out after %s.\n", traceID, options.timeout)
				return 3
			}
			continue
		}
		retryAttempt = 0
		current := traceSnapshotKey(result)
		if current != previous {
			if previous != "" && !jsonOutput {
				_, _ = fmt.Fprintln(osStdout, "\n--- trace update ---")
			}
			if jsonOutput {
				if code := jsonOut(json.NewEncoder(osStdout).Encode(result)); code != 0 {
					return code
				}
			} else {
				_ = renderTraceResult(traceID, result)
			}
			previous = current
		}
		if traceWatchComplete(result) {
			if result.Partial {
				return 3
			}
			if len(result.Matches) == 0 && len(result.Invocations) == 0 && len(result.AgentRuns) == 0 {
				return 1
			}
			return 0
		}
		if !waitTraceWatch(watchCtx, options.interval) {
			_, _ = fmt.Fprintf(osStderr, "Trace %s watch timed out after %s.\n", traceID, options.timeout)
			return 3
		}
	}
}

func traceWatchRetryableError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// The trace endpoint is read-only, so transport and decoding failures
		// are safe to retry while the overall watch timeout remains in force.
		return true
	}
	status := apiErr.Problem.Status
	return status == 408 || status == 425 || status == 429 || status >= 500
}

func traceWatchRetryAfter(err error) *int64 {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.RetryAfterSeconds
	}
	return nil
}

func traceWatchRetryDelay(attempt int, retryAfter *int64) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := traceWatchRetryBase
	for i := 1; i < attempt && delay < traceWatchRetryMax; i++ {
		if delay > traceWatchRetryMax/2 {
			delay = traceWatchRetryMax
			break
		}
		delay *= 2
	}
	if retryAfter != nil && *retryAfter > 0 {
		if *retryAfter >= int64(traceWatchRetryMax/time.Second) {
			return traceWatchRetryMax
		}
		hint := time.Duration(*retryAfter) * time.Second
		if hint > delay {
			delay = hint
		}
	}
	if delay > traceWatchRetryMax {
		return traceWatchRetryMax
	}
	return delay
}

func waitTraceWatch(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func traceSnapshotKey(result api.AccountTraceLookupResponse) string {
	result.GeneratedAt = time.Time{}
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Sprintf("%d/%d/%d/%d/%t", len(result.Matches), len(result.Invocations), len(result.Logs), len(result.Spans), result.Partial)
	}
	return string(encoded)
}

func traceWatchComplete(result api.AccountTraceLookupResponse) bool {
	for _, run := range result.AgentRuns {
		if run.FinishedAt == nil {
			return false
		}
	}
	if len(result.Invocations) == 0 {
		return len(result.AgentRuns) > 0 || len(result.Matches) > 0 || len(result.Logs) > 0 || len(result.Spans) > 0
	}
	for _, invocation := range result.Invocations {
		switch invocation.State {
		case "completed", "failed", "cancelled", "dead_letter":
		default:
			return false
		}
	}
	return true
}

func renderTraceResult(traceID string, result api.AccountTraceLookupResponse) int {
	if jsonOutput {
		code := jsonOut(writeJSON(result))
		if code != 0 {
			return code
		}
		if traceEmpty(result) {
			return 1
		}
		return 0
	}

	if traceEmpty(result) {
		if result.Partial {
			_, _ = fmt.Fprintf(osStdout, "Trace %s was not found; some trace data could not be queried.\n", traceID)
		} else {
			_, _ = fmt.Fprintf(osStdout, "No retained request evidence for trace %s.\n", traceID)
			_, _ = fmt.Fprintln(osStdout, traceSamplingNote)
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "TRACE %s · %d app match(es) · %d invocation(s) · %d HTTP log(s) · %d span(s)\n", traceID, len(result.Matches), len(result.Invocations), len(result.Logs), len(result.Spans))
		renderTraceAgentRuns(osStdout, result.AgentRuns)
		if len(result.Matches) > 0 {
			_, _ = fmt.Fprintln(osStdout, "MATCHES")
			for _, match := range result.Matches {
				request := match.Request
				_, _ = fmt.Fprintf(osStdout, "  %s · %s · HTTP %d · %d ms · telemetry row %s\n",
					match.App, requestLine(request.Method, request.Route), request.Status, request.LatencyMS, request.ID)
				if breakdown := traceMatchBreakdown(match); breakdown != "" {
					_, _ = fmt.Fprintf(osStdout, "      %s\n", breakdown)
				}
			}
		}
		if len(result.Invocations) > 0 {
			_, _ = fmt.Fprintln(osStdout, "INVOCATIONS")
			for _, inv := range result.Invocations {
				_, _ = fmt.Fprintf(osStdout, "  %s · %s %s · state=%s · attempts=%d · created_at=%s",
					inv.App, inv.Source, inv.ID, inv.State, inv.Attempts, inv.CreatedAt)
				if inv.QueueName != "" {
					_, _ = fmt.Fprintf(osStdout, " · queue=%s", inv.QueueName)
				}
				if inv.StartedAt != "" {
					_, _ = fmt.Fprintf(osStdout, " · started_at=%s", inv.StartedAt)
				}
				if duration, ok := invocationDuration(inv); ok {
					_, _ = fmt.Fprintf(osStdout, " · total=%s", formatTraceDuration(duration))
				}
				_, _ = fmt.Fprintln(osStdout)
			}
		}
		if len(result.Logs) > 0 {
			_, _ = fmt.Fprintln(osStdout, "HTTP ACCESS LOGS")
			for _, event := range result.Logs {
				_, _ = fmt.Fprintf(osStdout, "  %s · %s · %s %s · status=%d · latency=%dms · event %s\n",
					event.Timestamp, event.App, event.Method, event.Route, event.Status, logQueryLatencyMS(event), event.ID)
			}
			if result.LogsTruncated {
				_, _ = fmt.Fprintln(osStdout, "HTTP access logs truncated to the newest retained events")
			}
		}
		renderTraceWaterfall(osStdout, result)
		if len(result.Spans) == 0 {
			_, _ = fmt.Fprintln(osStdout, "span tree: no linked OTel spans")
			if len(result.Matches) == 0 {
				_, _ = fmt.Fprintln(osStdout, traceSamplingNote)
			}
		} else {
			_, _ = fmt.Fprintln(osStdout, "SPAN TREE")
			roots := buildDebugTraceRoots(result.Spans)
			for i, root := range roots {
				renderDebugTraceNode(osStdout, root, "", i == len(roots)-1, make(map[*debugTraceNode]bool))
			}
			if result.SpansTruncated {
				_, _ = fmt.Fprintln(osStdout, "span tree truncated to the slowest retained spans")
			}
		}
	}
	for _, item := range result.Errors {
		_, _ = fmt.Fprintln(osStderr, traceLookupErrorLine(item))
	}
	if result.Partial {
		return 3
	}
	if traceEmpty(result) {
		return 1
	}
	return 0
}

// traceEmpty reports a lookup that found nothing to show.
func traceEmpty(result api.AccountTraceLookupResponse) bool {
	return len(result.Matches) == 0 && len(result.Invocations) == 0 && len(result.Logs) == 0 && len(result.AgentRuns) == 0
}

// renderTraceAgentRuns shows the hosted agent runs of a trace: the one whose
// steps made these requests, or the ones a request started.
func renderTraceAgentRuns(w io.Writer, runs []api.AccountTraceAgentRun) {
	if len(runs) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "AGENT RUNS")
	for _, run := range runs {
		how := "this trace is the run's own"
		if run.Relation == api.AccountTraceAgentRunStarted {
			how = "started by a request of this trace"
		}
		_, _ = fmt.Fprintf(w, "  %s@%d · %s · %s · %s · gregale agent run trace %s\n", terminalSafe(run.Agent), run.AgentVersion, run.State,
			run.QueuedAt.UTC().Format(time.RFC3339), how, run.ID)
	}
}

func validTraceID(value string) bool {
	if len(value) != 32 || value == "00000000000000000000000000000000" {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 16 && value == strings.ToLower(value)
}

type traceWaterfallEntry struct {
	start   time.Time
	end     time.Time
	label   string
	pending bool
}

// logQueryLatencyMS is an access log's latency, 0 when the row carries none.
func logQueryLatencyMS(event api.LogQueryEvent) int {
	if event.LatencyMS == nil {
		return 0
	}
	return *event.LatencyMS
}

// renderTraceWaterfall renders a bounded, relative timeline from the safe
// timestamps already present in the account trace response. It deliberately
// keeps labels metadata-only: no payloads, headers, or customer attributes
// are introduced by the CLI.
func renderTraceWaterfall(w io.Writer, result api.AccountTraceLookupResponse) {
	entries := make([]traceWaterfallEntry, 0, len(result.Spans)+len(result.Invocations)+len(result.Logs))
	for _, span := range result.Spans {
		start, end, ok := spanWindow(span)
		if !ok {
			continue
		}
		entries = append(entries, traceWaterfallEntry{
			start: start,
			end:   end,
			label: fmt.Sprintf("%s [%s]", span.Name, span.Kind),
		})
	}
	for _, inv := range result.Invocations {
		created, err := time.Parse(time.RFC3339Nano, inv.CreatedAt)
		if err != nil {
			continue
		}
		started, startErr := time.Parse(time.RFC3339Nano, inv.StartedAt)
		completed, completedErr := time.Parse(time.RFC3339Nano, inv.CompletedAt)
		label := traceInvocationLabel(inv)
		attempt := inv.Attempts
		if attempt < 1 {
			attempt = 1
		}
		if inv.StartedAt != "" && startErr == nil && !started.Before(created) {
			entries = append(entries, traceWaterfallEntry{
				start: created,
				end:   started,
				label: fmt.Sprintf("%s · enqueued → latest claim (attempt=%d)", label, attempt),
			})
			if inv.CompletedAt != "" && completedErr == nil && !completed.Before(started) {
				entries = append(entries, traceWaterfallEntry{
					start: started,
					end:   completed,
					label: fmt.Sprintf("%s · latest attempt → completion", label),
				})
			} else {
				entries = append(entries, traceWaterfallEntry{
					start:   started,
					label:   fmt.Sprintf("%s · state=%s after latest claim", label, inv.State),
					pending: true,
				})
			}
			continue
		}
		if inv.CompletedAt != "" && completedErr == nil && !completed.Before(created) {
			// Older retained rows may not have a claim timestamp. Keep their
			// end-to-end lifecycle visible without implying a queue/execute split.
			entries = append(entries, traceWaterfallEntry{
				start: created,
				end:   completed,
				label: fmt.Sprintf("%s · lifecycle (start timestamp unavailable)", label),
			})
			continue
		}
		entries = append(entries, traceWaterfallEntry{
			start:   created,
			label:   fmt.Sprintf("%s · state=%s", label, inv.State),
			pending: true,
		})
	}
	for _, event := range result.Logs {
		// An access log is stamped when the response completed, so the
		// request began its latency earlier. Plotting the stamp as the start
		// drew a parent request after the calls it made (ADR-20261110090000).
		end, err := time.Parse(time.RFC3339Nano, event.Timestamp)
		if err != nil {
			continue
		}
		start := end.Add(-time.Duration(logQueryLatencyMS(event)) * time.Millisecond)
		entries = append(entries, traceWaterfallEntry{
			start: start,
			end:   end,
			label: fmt.Sprintf("%s · HTTP %s · status=%d", event.App, requestLine(event.Method, event.Route), event.Status),
		})
	}
	if len(entries) == 0 {
		return
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].start.Equal(entries[j].start) {
			return entries[i].end.Before(entries[j].end)
		}
		return entries[i].start.Before(entries[j].start)
	})
	origin := entries[0].start
	_, _ = fmt.Fprintln(w, "WATERFALL (relative to earliest retained event)")
	for _, entry := range entries {
		startMS := entry.start.Sub(origin).Seconds() * 1000
		if entry.pending {
			_, _ = fmt.Fprintf(w, "  %8.2fms · pending   | %s\n", startMS, entry.label)
			continue
		}
		duration := entry.end.Sub(entry.start)
		if duration < 0 {
			duration = 0
		}
		_, _ = fmt.Fprintf(w, "  %8.2fms → %-8s | %s\n", startMS, formatTraceDuration(duration), entry.label)
	}
}

// traceMatchBreakdown splits one matched request's latency into the wake it
// waited for and the time its runtime reported for the app, when known.
// Latency and app time are retained as bucket upper bounds, so the remainder
// is approximate.
func traceMatchBreakdown(match api.AccountTraceMatch) string {
	request := match.Request
	var parts []string
	if request.TraceInferred {
		// ADR-1138: the caller did not forward trace context; Gregale linked
		// the call because the caller was serving exactly one request.
		parts = append(parts, "trace linked by Gregale")
	}
	wakeMS := 0
	switch {
	case match.Wake != nil && match.Wake.Thawed:
		// A thaw resumes a frozen instance under its original wake ID; the
		// original boot is not what this request waited for (H12-49).
		wakeMS = int(match.Wake.ThawMS)
		thaw := "resumed a frozen instance"
		if wakeMS > 0 {
			thaw += fmt.Sprintf(" in %d ms", wakeMS)
		}
		parts = append(parts, fmt.Sprintf("%s (wake %s)", thaw, match.Wake.WakeID))
	case match.Wake != nil && match.Wake.ReadyInMS > 0:
		wakeMS = int(match.Wake.ReadyInMS)
		how := "woke"
		if match.Wake.Method != "" {
			how = "woke by " + match.Wake.Method
		}
		parts = append(parts, fmt.Sprintf("%s in %d ms (wake %s)", how, wakeMS, match.Wake.WakeID))
		if note := traceWakeFallback(*match.Wake); note != "" {
			parts = append(parts, note)
		}
	case request.ColdBoot:
		wake := "found the app parked"
		if request.WakeID != "" {
			wake += " (wake " + request.WakeID + ")"
		}
		parts = append(parts, wake)
	}
	appMS := 0
	if request.Guest != nil && request.Guest.DurationMS > 0 {
		appMS = request.Guest.DurationMS
		parts = append(parts, fmt.Sprintf("app ≈%d ms", appMS))
	}
	if wakeMS > 0 && appMS > 0 && request.LatencyMS > wakeMS+appMS {
		parts = append(parts, fmt.Sprintf("other ≈%d ms", request.LatencyMS-wakeMS-appMS))
	}
	return strings.Join(parts, " · ")
}

// traceWakeFallback says when vmmd ran another method than the one planned,
// such as a restore that fell back to a cold boot (Hunt 12 H12-49).
func traceWakeFallback(wake api.AccountTraceWake) string {
	if wake.PlannedMethod == "" || wake.PlannedMethod == wake.Method {
		return ""
	}
	note := "planned " + wake.PlannedMethod
	if wake.PlannedMethod == "restore" && wake.Method == "cold_boot" {
		note = "the planned restore fell back to a cold boot"
	}
	if wake.RestoreFallbackReason == "after_restore_failed" {
		note += " because the app's after-restore hook failed"
	}
	return note
}

func traceInvocationLabel(inv api.AccountTraceInvocation) string {
	if inv.QueueName != "" {
		return fmt.Sprintf("%s · queue=%s · invocation=%s", inv.App, inv.QueueName, inv.ID)
	}
	return fmt.Sprintf("%s · %s %s", inv.App, inv.Source, inv.ID)
}

func invocationDuration(inv api.AccountTraceInvocation) (time.Duration, bool) {
	created, err := time.Parse(time.RFC3339Nano, inv.CreatedAt)
	if err != nil || inv.CompletedAt == "" {
		return 0, false
	}
	completed, err := time.Parse(time.RFC3339Nano, inv.CompletedAt)
	if err != nil || completed.Before(created) {
		return 0, false
	}
	return completed.Sub(created), true
}

func spanWindow(span api.DebugTelemetrySpan) (time.Time, time.Time, bool) {
	start, startErr := time.Parse(time.RFC3339Nano, span.StartTime)
	end, endErr := time.Parse(time.RFC3339Nano, span.EndTime)
	duration, durationOK := traceDurationFromNanos(span.DurationNanos)
	if startErr != nil && endErr != nil {
		return time.Time{}, time.Time{}, false
	}
	if startErr != nil {
		if !durationOK {
			return time.Time{}, time.Time{}, false
		}
		start = end.Add(-duration)
	}
	if endErr != nil {
		if !durationOK {
			return time.Time{}, time.Time{}, false
		}
		end = start.Add(duration)
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

func traceDurationFromNanos(nanos uint64) (time.Duration, bool) {
	const maxDurationNanos = uint64(1<<63 - 1)
	if nanos > maxDurationNanos {
		return 0, false
	}
	return time.Duration(nanos), true
}

func formatTraceDuration(duration time.Duration) string {
	return fmt.Sprintf("%.2fms", float64(duration)/float64(time.Millisecond))
}

// traceLookupErrorLine names the app whose evidence failed, or none when the
// account-wide read failed.
func traceLookupErrorLine(item api.AccountTraceLookupError) string {
	if item.App == "" {
		return "trace: " + item.Detail
	}
	return fmt.Sprintf("trace %s: %s", item.App, item.Detail)
}

// traceSamplingNote explains a trace with no request row: the gateway keeps
// its own row, the one spans attach to, for the first
// api.GatewayRequestTelemetryTracedExactPerBucket traced requests of each
// route, method and status per minute and node, and counts the rest in an
// aggregate row. A busy app's other traces were invisible with no word why
// (Observe audit 2026-11-21, finding 9).
var traceSamplingNote = fmt.Sprintf("note: on a busy app the gateway keeps a request record (and its spans) for the first %d traced requests per route, method and status each minute; later traces are counted in the totals but not kept.", api.GatewayRequestTelemetryTracedExactPerBucket)
