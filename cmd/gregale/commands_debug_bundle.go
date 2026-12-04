package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugIncidentBundleSchema = "gregale.debug.bundle/v2"

var debugBundleValueFlags = map[string]bool{
	"app": true, "environment": true, "since": true, "route": true, "source": true, "mirror": true, "output": true,
	"window-end": true, "serving-releases": true, "finding-environment-id": true, "signal": true,
	"startup-group": true, "report": true, "incident-dir": true, "wait": true,
}

// debugIncidentBundle is deliberately composed only from debugger-safe API
// DTOs. It is suitable for attaching to a support ticket: request bodies,
// credentials, raw span attributes, and raw SQL never enter the bundle.
type debugIncidentBundle struct {
	SchemaVersion string                           `json:"schema_version"`
	GeneratedAt   string                           `json:"generated_at"`
	AppSlug       string                           `json:"app_slug"`
	Request       api.DebugTelemetryRequestItem    `json:"request"`
	Evidence      api.DebugRequestEvidenceResponse `json:"evidence"`
	Coverage      api.DebugCoverageResponse        `json:"coverage"`
	Regressions   []api.DebugRegressionItem        `json:"regressions,omitempty"`
	Compare       *api.DebugCompareResponse        `json:"compare,omitempty"`
	Sources       []string                         `json:"sources"`
	Limitations   []string                         `json:"limitations"`
	Redaction     debugIncidentBundleRedaction     `json:"redaction"`
}

type debugIncidentBundleRedaction struct {
	Profile  string   `json:"profile"`
	Excluded []string `json:"excluded"`
}

// cmdDebugBundle exports the current scoped finding or the existing
// exact-request investigation when both positional arguments are supplied.
func cmdDebugBundle(args []string) int {
	fs := newFlagSet("debug bundle", flag.ContinueOnError)
	app := fs.String("app", "", appSlugFlagUsage)
	environment := fs.String("environment", "", "registered environment for scoped capture")
	since := fs.String("since", "", "exact-request regression/compare lookback window (e.g. 1h, 24h, 3d)")
	route := fs.String("route", "", "exact METHOD /path for scoped capture, or a route filter for a deployment comparison")
	topRoute := fs.Bool("top-route", false, "find and capture the confirmed route with the most observed 5xx")
	signal := fs.String("signal", "", "errors or latency for --route or --top-route, or auto for --top-route")
	wait := fs.Duration("wait", 0, "maximum time to wait for automatic capture evidence")
	startupGroup := fs.String("startup-group", "", "startup group for route latency (warm or cold-start)")
	windowEnd := fs.String("window-end", "", "original route finding window end (RFC3339)")
	serving := fs.String("serving-releases", "", "original route finding serving release IDs, comma-separated")
	findingEnvironment := fs.String("finding-environment-id", "", "original named environment ID from route discovery")
	source := fs.String("source", "", "source deployment id for an optional comparison")
	mirror := fs.String("mirror", "", "mirror deployment id for an optional comparison")
	output := fs.String("output", "", "write the redacted JSON bundle to PATH (default stdout; use - for stdout)")
	directory := fs.String("incident-dir", "", "create the incident bundle in a private directory")
	resumeCapture := fs.Bool("resume-capture", false, "resume a pending automatic capture in --incident-dir")
	report := fs.String("report", "", "review a saved incident bundle offline")
	flagArgs, positional := normalizeDebugFlagArgs(args, debugBundleValueFlags)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	var reviewing bool
	fs.Visit(func(f *flag.Flag) { reviewing = reviewing || f.Name == "report" })
	if reviewing {
		if *report == "" || fs.NFlag() != 1 || len(positional) != 0 {
			return printErr("Invalid bundle review options", errors.New("use --report PATH on its own to review a saved bundle"))
		}
		return reviewDebugIncidentBundle(*report)
	}
	if *wait < 0 {
		return printErr("Invalid wait duration", errors.New("--wait must be zero or a positive duration"))
	}
	if *resumeCapture {
		var conflicting string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "resume-capture", "incident-dir", "wait":
			default:
				conflicting = f.Name
			}
		})
		if *directory == "" || len(positional) != 0 || conflicting != "" {
			return printErr("Invalid capture resume options", errors.New("use --resume-capture with --incident-dir and optional --wait"))
		}
		return resumeDebugIncidentCapture(*directory, *wait)
	}
	if *directory != "" && *output != "" {
		return printErr("Invalid bundle options", errors.New("use --incident-dir or --output to select a destination"))
	}
	pinned := *windowEnd != "" || *serving != "" || *findingEnvironment != ""
	if *topRoute && (*route != "" || pinned || len(positional) > 1) {
		return printErr("Invalid bundle options", errors.New("--top-route cannot be combined with an exact route, a pinned finding window, or a request ID"))
	}
	if *signal == "auto" && !*topRoute {
		return printErr("Invalid bundle options", errors.New("--signal auto requires --top-route"))
	}
	if *signal != "" && (*signal != "errors" && *signal != "latency" && *signal != "auto" || len(positional) > 1 || !*topRoute && *route == "") {
		return printErr("Invalid bundle options", errors.New("--signal must be errors, latency, or auto and requires scoped --route or --top-route capture"))
	}
	if *wait > 0 && *signal != "auto" {
		return printErr("Invalid bundle options", errors.New("--wait requires --top-route --signal auto"))
	}
	if *startupGroup != "" && (*signal != "latency" || (*route == "" && !*topRoute)) {
		return printErr("Invalid bundle options", errors.New("--startup-group requires --signal latency with --route or --top-route"))
	}
	if len(positional) > 2 {
		PrintUsage(os.Stderr, "usage: gregale debug bundle [<slug>] [--environment ENV] [--top-route | --route 'METHOD /path' [--window-end RFC3339 --serving-releases IDS]] [--signal errors|latency|auto] [--wait DURATION] [--startup-group warm|cold-start] [--output PATH | --incident-dir DIR] or gregale debug bundle <slug> <request-id-or-row-id> [--since D] [--source ID --mirror ID] [--route P] [--output PATH | --incident-dir DIR]", debugCmdDocsTopic)
		return 1
	}
	if len(positional) < 2 {
		if *since != "" || *source != "" || *mirror != "" {
			return printErr("Invalid bundle options", errors.New("--since, --source, and --mirror require an explicit <slug> and request ID"))
		}
		positional, err := mergeAppFlag(positional, *app, 1)
		if err != nil {
			return printErr("Invalid app", err)
		}
		slug, env, err := resolveDebugAppScope(positional, *environment)
		if err != nil {
			return printErr("Could not resolve debug target", err)
		}
		finding := mcpmanagement.RouteFindingWindow{WindowEnd: *windowEnd, EnvironmentID: *findingEnvironment}
		if *serving != "" {
			finding.ServingDeploymentIDs = strings.Split(*serving, ",")
		}
		destination, err := newDebugBundleOutput(*output, *directory)
		if err != nil {
			return printErr("Could not prepare incident directory", err)
		}
		defer destination.close()
		return exportScopedIncident(slug, env, *route, destination, finding, *topRoute, *signal, *startupGroup, *wait, nil)
	}
	if pinned {
		return printErr("Invalid bundle options", errors.New("route finding flags apply to scoped route capture"))
	}
	if *app != "" || *environment != "" {
		return printErr("Invalid bundle options", errors.New("exact-request mode uses <slug> <request-id>; --app and --environment apply to scoped capture"))
	}
	if (*source == "") != (*mirror == "") {
		return printErr("Incomplete deployment comparison", fmt.Errorf("--source and --mirror must be provided together"))
	}
	if *source != "" && *source == *mirror {
		return printErr("Invalid deployment comparison", fmt.Errorf("--source and --mirror must be different deployments"))
	}
	destination, err := newDebugBundleOutput(*output, *directory)
	if err != nil {
		return printErr("Could not prepare incident directory", err)
	}
	defer destination.close()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	slug, requestID := positional[0], positional[1]
	evidence, err := client.GetAppDebugRequestEvidence(ctx, slug, requestID)
	if err != nil {
		return printErr("Could not get debug request evidence", err)
	}
	regressions, err := client.ListAppDebugRegressions(ctx, slug, *since)
	if err != nil {
		return printErr("Could not list debugger regressions", err)
	}
	coverage, err := client.GetAppDebugCoverage(ctx, slug, *since)
	if err != nil {
		return printErr("Could not get debugger coverage", err)
	}
	bundle := debugIncidentBundle{
		SchemaVersion: debugIncidentBundleSchema,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		AppSlug:       slug,
		Request:       evidence.Request,
		Evidence:      debugBundleEvidence(evidence),
		Coverage:      coverage,
		Regressions:   regressions.Regressions,
		Sources:       []string{"request_telemetry", "wake_timeline", "guest_execution", "otel_spans", "regression_observations", "signal_coverage"},
		Limitations:   []string{"request_body_and_headers_are_unavailable", "raw_logs_and_span_attributes_are_excluded", "coverage_is_observed_persistence_coverage_not_capture_rate"},
		Redaction: debugIncidentBundleRedaction{
			Profile:  "debugger-safe",
			Excluded: []string{"request_body", "request_headers", "credentials", "raw_logs", "raw_span_attributes", "raw_sql"},
		},
	}
	if *source != "" {
		compare, err := client.CompareAppDebugDeployments(ctx, slug, *source, *mirror, *route, *since, "")
		if err != nil {
			return printErr("Could not compare debugger deployments", err)
		}
		bundle.Compare = &compare
	}
	if err := writeDebugIncidentBundle(destination, bundle); err != nil {
		return printErr("Could not write debugger bundle", err)
	}
	return 0
}

func resumeDebugIncidentCapture(path string, wait time.Duration) int {
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	return resumeDebugIncidentCaptureIn(dir, wait, "", nil, nil)
}

func resumeDebugIncidentCaptureIn(dir *debugIncidentDirectory, wait time.Duration, apiBase string, saved func() int, beforeCheck debugIncidentContinuationCheck) int {
	captures, active, err := dir.captureHistory()
	if err != nil {
		return printErr("Could not read capture history", err)
	}
	if active.Verification.Ready {
		return printErr("Could not resume capture", errors.New("the incident already has a verification baseline. Run debug verify with --incident-dir"))
	}
	if !active.canResumeCapture() || debugAutoCaptureWaitReason(active.selection) == "" {
		return printErr("Could not resume capture", errors.New("resume requires a pending automatic capture with a saved scope"))
	}
	retryAt := debugAutoCaptureSavedRetryAt(active)
	if retryAt != nil && time.Until(*retryAt) > wait {
		status, err := dir.status()
		if err != nil {
			return printErr("Could not read incident status", err)
		}
		return renderDebugIncidentContinuation(dir.path, status, "none", true, nil)
	}
	index := slices.IndexFunc(captures, func(capture debugIncidentCapture) bool {
		return capture.review.incidentDigest == active.incidentDigest
	})
	if index < 0 {
		return printErr("Could not resume capture", errors.New("the pending capture is missing from its history"))
	}
	previous, _, err := dir.readArtifact(captures[index].name)
	if err != nil {
		return printErr("Could not read the pending capture", err)
	}
	if debugVerificationIncidentDigest(previous) != active.incidentDigest {
		return printErr("Could not resume capture", errors.New("the pending capture changed while reading it"))
	}
	scope := active.captureScope
	environment := scope.Scope
	if environment == api.DefaultEnvScope {
		environment = ""
	}
	destination := debugBundleOutput{
		path: dir.bundlePath(), dir: dir, resumeScope: &scope, resumeRetryAt: retryAt, resumeBundle: previous, apiBase: apiBase,
	}
	destination.beforeCapture = beforeCheck.guard(active.incidentDigest, "")
	return exportScopedIncident(scope.App, environment, "", destination, mcpmanagement.RouteFindingWindow{}, true, "auto", "", wait, saved)
}

func exportScopedIncident(slug, environment, route string, destination debugBundleOutput, finding mcpmanagement.RouteFindingWindow, topRoute bool, signal, startupGroup string, wait time.Duration, saved func() int) int {
	client, err := authedClientForBase(destination.apiBase)
	if err != nil {
		return printErr("Not logged in", err)
	}
	expectedScope := destination.resumeScope
	capture := func(ctx context.Context) (json.RawMessage, error) {
		if check := destination.beforeCapture; check != nil {
			if err := check(); err != nil {
				return nil, err
			}
		}
		readCtx, cancel := context.WithTimeout(ctx, api.DefaultClientTimeout)
		defer cancel()
		switch {
		case topRoute:
			bundle, err := mcpmanagement.CaptureScopedIncidentForTopRouteWithStartupGroup(readCtx, client, slug, environment, signal, startupGroup)
			if err != nil || signal != "auto" {
				return bundle, err
			}
			var actual debugCaptureScope
			if err := json.Unmarshal(bundle, &actual); err != nil {
				return nil, fmt.Errorf("decode the automatic capture scope: %w", err)
			}
			if expectedScope == nil {
				expectedScope = &actual
			} else if actual != *expectedScope {
				return nil, errors.New("the saved app or environment identity could not be confirmed for this capture")
			}
			return bundle, nil
		case signal == "latency":
			return mcpmanagement.CaptureScopedIncidentForStartupGroup(readCtx, client, slug, environment, route, startupGroup, finding)
		default:
			return mcpmanagement.CaptureScopedIncidentForFinding(readCtx, client, slug, environment, route, finding)
		}
	}
	bundle, timedOut, err := runDebugBundleCapture(wait, destination.resumeRetryAt, destination.resumeBundle, capture)
	if code, stop := debugIncidentPlanStopCode(err); stop {
		return code
	}
	if err != nil {
		return printErr("Could not capture scoped incident", err)
	}
	if timedOut && len(bundle) == 0 {
		if check := destination.beforeCapture; check != nil {
			if err := check(); err != nil {
				if code, stop := debugIncidentPlanStopCode(err); stop {
					return code
				}
				return printErr("Could not recheck the capture plan", err)
			}
		}
		status, err := destination.dir.status()
		if err != nil {
			return printErr("Could not read incident status", err)
		}
		status.WaitTimedOut = true
		return renderDebugIncidentContinuation(destination.dir.path, status, "none", false, nil)
	}
	var receipt struct {
		SchemaVersion string                           `json:"schema_version"`
		App           string                           `json:"app"`
		Scope         string                           `json:"scope"`
		Status        string                           `json:"status"`
		Path          string                           `json:"path"`
		Selection     *mcpmanagement.TopRouteSelection `json:"route_selection,omitempty"`
		Route         *mcpmanagement.RouteIncident     `json:"route,omitempty"`
		Recovery      *mcpmanagement.Recovery          `json:"recovery,omitempty"`
		NextCommand   string                           `json:"next_command,omitempty"`
		WaitTimedOut  bool                             `json:"wait_timed_out,omitempty"`
	}
	if err := json.Unmarshal(bundle, &receipt); err != nil {
		return printErr("Could not read incident receipt", err)
	}
	receipt.WaitTimedOut = timedOut
	var document any = bundle
	refresh := receipt.Route != nil && receipt.Route.CanRefreshFinding()
	if refresh {
		receipt.NextCommand = debugScopedCommand("status", environment) + " --routes -- " + recoveryArgument(slug)
	}
	if refresh || timedOut {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(bundle, &fields); err != nil {
			return printErr("Could not read incident bundle", err)
		}
		if refresh {
			fields["next_command"], _ = json.Marshal(receipt.NextCommand)
		}
		if timedOut {
			fields["wait_timed_out"] = json.RawMessage("true")
		}
		document = fields
	}
	output := destination.path
	if output == "" || output == "-" {
		return jsonOut(writeJSONTo(osStdout, document))
	}
	var data bytes.Buffer
	if err := writeJSONTo(&data, document); err != nil {
		return printErr("Could not encode incident bundle", err)
	}
	if err := destination.save(data.Bytes()); err != nil {
		if code, stop := debugIncidentPlanStopCode(err); stop {
			return code
		}
		return printErr("Could not write debugger bundle", err)
	}
	if saved != nil {
		return saved()
	}
	output = destination.path
	receipt.Path = output
	if receipt.Route == nil {
		receipt.Recovery = nil
	}
	if jsonOutput {
		return jsonOut(writeJSONTo(osStdout, receipt))
	}
	PrintOK(osStdout, "Wrote scoped incident bundle for %s (%s) to %s (%s).", slug, receipt.Scope, output, receipt.Status)
	if timedOut {
		_, _ = fmt.Fprintln(osStdout, "  Capture wait expired. This bundle contains the latest completed capture.")
	}
	if selection := receipt.Selection; selection != nil {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", selection.Summary)
		if selection.RetryAt != nil && selection.RetryAt.After(time.Now()) {
			_, _ = fmt.Fprintf(osStdout, "  Next eligible check at %s.\n", selection.RetryAt.Format(time.RFC3339Nano))
		}
	}
	if r := receipt.Route; r != nil {
		verdict := strings.ReplaceAll(r.Verdict, "_", " ")
		if r.Latency != nil && r.Latency.StartupGroup != "" {
			verdict = r.Latency.StartupGroup + " " + verdict
		}
		_, _ = fmt.Fprintf(osStdout, "  Route    %s %s — %s\n  %s\n", r.Selector.Method, r.Selector.Path, verdict, r.Summary)
		if r.Latency != nil {
			renderDebugRouteLatency(osStdout, slug, r.Latency)
			return 0
		}
		if r.FindingWindow != nil {
			_, _ = fmt.Fprintf(osStdout, "  Finding window ended  %s\n", r.FindingWindow.WindowEnd)
		}
		if receipt.NextCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "  Fresh scan  %s\n", receipt.NextCommand)
		}
		if o := r.Observation; o != nil {
			_, _ = fmt.Fprintf(osStdout, "  Current  %d/%d observed 5xx\n", o.ServerErrors, o.RequestCount)
		}
		leadCommand := renderDebugRouteInvestigationLead(osStdout, slug, r.InvestigationLead)
		if comparison := r.RolloutComparison; comparison != nil {
			_, _ = fmt.Fprintf(osStdout, "  What changed?  %s\n", comparison.Summary)
			for _, entry := range []struct {
				label string
				value *api.DebugRouteRolloutWindow
			}{{"Before", comparison.Before}, {"After", comparison.After}} {
				if w := entry.value; w != nil {
					_, _ = fmt.Fprintf(osStdout, "    %-6s %d/%d observed 5xx", entry.label, w.ServerErrors, w.RequestCount)
					if w.DeploymentID != "" {
						_, _ = fmt.Fprintf(osStdout, "  · release %s", w.DeploymentID)
					}
					_, _ = fmt.Fprintln(osStdout)
				}
			}
			if diff := comparison.ReleaseDiff; diff != nil {
				_, _ = fmt.Fprintf(osStdout, "    Release changes  %s\n", diff.Summary)
			}
			if !renderDebugReleaseDiffAction(osStdout, comparison.ReleaseDiff) && comparison.Inspect != nil {
				_, _ = fmt.Fprintf(osStdout, "    Inspect  %s deployment %s --app %s\n",
					deployRecoveryCLI(), recoveryArgument(comparison.DeploymentID), recoveryArgument(slug))
			}
		}
		comparedCommand := renderDebugRouteRequestComparison(osStdout, slug, r.RequestComparison, leadCommand)
		primaryCommand := debugRequestHandoffCommand(slug, receipt.Recovery)
		if primaryCommand == leadCommand || primaryCommand == comparedCommand {
			primaryCommand = ""
		}
		if patterns := r.FailurePatterns; patterns != nil {
			_, _ = fmt.Fprintf(osStdout, "  Patterns %s (%d/%d retained samples examined)\n  %s\n",
				patterns.Status, patterns.ExaminedCount, patterns.SampleCount, patterns.Summary)
			for _, pattern := range patterns.Patterns {
				_, _ = fmt.Fprintf(osStdout, "    %d/%d sampled failures  %s\n", pattern.RequestCount, patterns.SampleCount, pattern.Label)
				if command := debugRequestHandoffCommand(slug, pattern.Representative); command != "" && command != leadCommand && command != comparedCommand {
					_, _ = fmt.Fprintf(osStdout, "      Inspect  %s\n", command)
					if command == primaryCommand {
						primaryCommand = ""
					}
				}
			}
			if patterns.Incomplete {
				_, _ = fmt.Fprintf(osStdout, "    Sample limit %d, unavailable %d, unclassified %d, truncated %d\n",
					patterns.SampleLimit, patterns.UnavailableCount, patterns.UnclassifiedCount, patterns.TruncatedCount)
			}
		}
		if primaryCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "  Next     %s\n", primaryCommand)
		}
	}
	return 0
}

func renderDebugRouteLatency(w io.Writer, app string, latency *mcpmanagement.RouteLatencyIncident) {
	base, current := latency.Baseline, latency.Current
	if latency.StartupGroup != "" {
		_, _ = fmt.Fprintf(w, "  Route-wide p95  %d ms → %d ms (%s)\n",
			base.P95MS, current.P95MS, strings.ReplaceAll(latency.RouteVerdict, "_", " "))
	} else {
		_, _ = fmt.Fprintf(w, "  P95 latency  %d ms → %d ms (%+d ms)\n", base.P95MS, current.P95MS, current.P95MS-base.P95MS)
	}
	for _, side := range []struct {
		label  string
		window api.DebugRouteLatencyWindow
	}{{"Baseline", base}, {"Current", current}} {
		v := side.window
		_, _ = fmt.Fprintf(w, "    %-8s %d requests · %s to %s · release %s\n",
			side.label, v.RequestCount, v.WindowStart.Format(time.RFC3339), v.WindowEnd.Format(time.RFC3339), v.DeploymentID)
	}
	if breakdown := latency.StartupBreakdown; breakdown != nil {
		renderDebugLatencyStartupBreakdown(w, breakdown)
	}
	if diff := latency.ReleaseDiff; diff != nil {
		renderDebugLatencyReleaseDiff(w, diff)
	}
	if sample := latency.Sample; sample != nil {
		if latency.StartupGroup != "" {
			_, _ = fmt.Fprintf(w, "  %s request evidence\n", latency.StartupGroup)
		}
		if pair := latency.Comparison; pair != nil && pair.Faster != nil {
			renderDebugLatencyRequestComparison(w, app, sample, pair)
		} else {
			renderDebugSlowRequest(w, sample, "  ")
			renderDebugLatencyInspectAction(w, app, "request", sample)
			if pair != nil {
				_, _ = fmt.Fprintf(w, "  %s\n", pair.Summary)
			}
		}
	} else if latency.StartupGroup != "" {
		switch latency.SampleStatus {
		case "insufficient_traffic":
			_, _ = fmt.Fprintf(w, "  Too few %s requests to measure current p95 and select a slow request.\n", latency.StartupGroup)
		case "no_retained_sample":
			_, _ = fmt.Fprintf(w, "  No individual %s request at or above its group p95 was available in this window.\n", latency.StartupGroup)
		default:
			_, _ = fmt.Fprintf(w, "  A slow %s request could not be verified in this window.\n", latency.StartupGroup)
		}
	} else {
		_, _ = fmt.Fprintln(w, "  A verified slow request was unavailable for this window.")
	}
	if comparison := latency.BaselineComparison; comparison != nil && comparison.Reason != "current_request_unavailable" {
		renderDebugLatencyBaselineComparison(w, app, latency.Sample, comparison)
	}
}

func renderDebugLatencyStartupBreakdown(w io.Writer, breakdown *mcpmanagement.RouteLatencyStartupBreakdown) {
	row := func(label, baseline, current string) {
		_, _ = fmt.Fprintf(w, "  %-18s %-37s %s\n", label, baseline, current)
	}
	row("Startup status", "Baseline", "Current")
	row("Warm p95", formatDebugLatencyCohort(breakdown.Warm.Baseline), formatDebugLatencyCohort(breakdown.Warm.Current))
	row("Cold-start p95", formatDebugLatencyCohort(breakdown.ColdStart.Baseline), formatDebugLatencyCohort(breakdown.ColdStart.Current))
	row("Cold-start share", fmt.Sprintf("%.1f%%", breakdown.BaselineColdStartSharePct),
		fmt.Sprintf("%.1f%%", breakdown.CurrentColdStartSharePct))
	if wake := breakdown.Wake; wake != nil {
		_, _ = fmt.Fprintf(w, "  Cold-start wake  %s\n", wake.Summary)
		if wake.StartupMS != nil {
			_, _ = fmt.Fprintf(w, "    Recorded startup  %d ms\n", *wake.StartupMS)
		}
		renderDebugWakeTimeline(w, wake)
	}
}

func renderDebugWakeTimeline(w io.Writer, wake *mcpmanagement.RouteLatencyColdStartWake) {
	if wake == nil || wake.Timeline == nil {
		return
	}
	app, _ := wake.Timeline.Arguments["app"].(string)
	wakeID, _ := wake.Timeline.Arguments["wake_id"].(string)
	if app != "" && wakeID != "" {
		_, _ = fmt.Fprintf(w, "    Inspect wake timeline  %s app wake-timeline %s %s\n",
			deployRecoveryCLI(), recoveryArgument(app), recoveryArgument(wakeID))
	}
}

func formatDebugLatencyCohort(v api.DebugRouteLatencyCohortWindow) string {
	if v.P95MS == nil {
		return fmt.Sprintf("insufficient traffic (%d requests)", v.RequestCount)
	}
	return fmt.Sprintf("%d ms (%d requests)", *v.P95MS, v.RequestCount)
}

func renderDebugLatencyReleaseDiff(w io.Writer, diff *mcpmanagement.RouteReleaseDiff) {
	_, _ = fmt.Fprintf(w, "  What changed?  %s\n", diff.Summary)
	if d := diff.Details; d != nil {
		for _, k := range d.Config.Variables {
			_, _ = fmt.Fprintf(w, "    Variable %s %s\n", k.Key, k.Change)
		}
		for _, k := range d.Config.Secrets {
			_, _ = fmt.Fprintf(w, "    Secret key %s %s\n", k.Key, k.Change)
		}
		for _, p := range d.Dependencies.Changed {
			_, _ = fmt.Fprintf(w, "    Package %s %s → %s\n", p.Name, orDash(p.From), orDash(p.To))
		}
		for _, p := range d.Dependencies.Added {
			_, _ = fmt.Fprintf(w, "    Package %s added (%s)\n", p.Name, orDash(p.To))
		}
		for _, p := range d.Dependencies.Removed {
			_, _ = fmt.Fprintf(w, "    Package %s removed (was %s)\n", p.Name, orDash(p.From))
		}
		for _, f := range d.Runtime {
			field := strings.ReplaceAll(f.Field, "_", " ")
			if f.From == "" && f.To == "" {
				_, _ = fmt.Fprintf(w, "    Setting %s changed\n", field)
			} else {
				_, _ = fmt.Fprintf(w, "    Setting %s  %s → %s\n", field, orDash(f.From), orDash(f.To))
			}
		}
		if d.DetailsTruncated {
			_, _ = fmt.Fprintln(w, "    More details in the release diff.")
		}
	}
	renderDebugReleaseDiffAction(w, diff)
}

func renderDebugReleaseDiffAction(w io.Writer, diff *mcpmanagement.RouteReleaseDiff) bool {
	if diff == nil || diff.Compare == nil {
		return false
	}
	args := diff.Compare.Arguments
	app, _ := args["app"].(string)
	current, _ := args["deployment_id"].(string)
	baseline, _ := args["against"].(string)
	if app == "" || current == "" || baseline == "" {
		return false
	}
	_, _ = fmt.Fprintf(w, "    Compare these releases  %s\n", debugReleaseDiffCommand(app, current, baseline))
	return true
}

func debugReleaseDiffCommand(app, current, baseline string) string {
	return releaseDiffCommand(deployRecoveryCLI(), app, current, baseline)
}

func releaseDiffCommand(cli, app, current, baseline string) string {
	return fmt.Sprintf("%s release diff %s --against %s --app %s",
		cli, recoveryArgument(current), recoveryArgument(baseline), recoveryArgument(app))
}

func renderDebugLatencyRequestComparison(w io.Writer, app string, slow *mcpmanagement.RouteLatencyRequest, comparison *mcpmanagement.RouteLatencyRequestComparison) {
	fast := comparison.Faster
	_, _ = fmt.Fprintf(w, "  Request timings (same release, %s)\n", comparison.StartupMode)
	row := func(label, slowValue, fastValue string) {
		_, _ = fmt.Fprintf(w, "    %-30s %16s %18s\n", label, slowValue, fastValue)
	}
	row("", fmt.Sprintf("Slow (HTTP %d)", slow.HTTPStatus), fmt.Sprintf("Faster (HTTP %d)", fast.HTTPStatus))
	renderDebugLatencyTimingRows(row, slow, fast)
	if dep := comparison.Dependency; dep != nil {
		row(dep.Label+" longest call", fmt.Sprintf("%.2f ms", dep.SlowMS), fmt.Sprintf("%.2f ms", dep.FasterMS))
	} else if slow.Dependency != "" || fast.Dependency != "" {
		timing := func(sample *mcpmanagement.RouteLatencyRequest) string {
			if sample.Dependency == "" {
				return "unavailable"
			}
			return fmt.Sprintf("%s · %.2f ms", sample.Dependency, sample.DependencyMS)
		}
		row("Slowest retained dependency", timing(slow), timing(fast))
	}
	renderDebugIncompleteTimingEvidence(w, comparison.IncompleteTimings)
	renderDebugLatencyInspectAction(w, app, "slow request", slow)
	renderDebugLatencyInspectAction(w, app, "faster request", fast)
}

func renderDebugLatencyBaselineComparison(w io.Writer, app string, regressed *mcpmanagement.RouteLatencyRequest, comparison *mcpmanagement.RouteLatencyBaselineComparison) {
	_, _ = fmt.Fprintln(w, "  Request timings before and during the regression")
	before := comparison.Baseline
	if before == nil || regressed == nil {
		_, _ = fmt.Fprintf(w, "    %s\n", comparison.Summary)
		return
	}
	width := max(20, len(comparison.BaselineDeploymentID), len(comparison.RegressedDeploymentID))
	row := func(label, beforeValue, regressedValue string) {
		_, _ = fmt.Fprintf(w, "    %-30s %*s %*s\n", label, width, beforeValue, width, regressedValue)
	}
	row("", fmt.Sprintf("Before (HTTP %d)", before.HTTPStatus), fmt.Sprintf("Regressed (HTTP %d)", regressed.HTTPStatus))
	row("Release", comparison.BaselineDeploymentID, comparison.RegressedDeploymentID)
	renderDebugLatencyTimingRows(row, before, regressed)
	if d := comparison.Dependency; d != nil {
		row(d.Label+" longest call", fmt.Sprintf("%.2f ms", d.BaselineMS), fmt.Sprintf("%.2f ms", d.RegressedMS))
	}
	renderDebugIncompleteTimingEvidence(w, comparison.IncompleteTimings)
	renderDebugLatencyInspectAction(w, app, "baseline request", before)
	renderDebugLatencyInspectAction(w, app, "regressed request", regressed)
}

func renderDebugLatencyTimingRows(row func(string, string, string), left, right *mcpmanagement.RouteLatencyRequest) {
	row("Total latency", fmt.Sprintf("%d ms", left.RetainedLatencyMS), fmt.Sprintf("%d ms", right.RetainedLatencyMS))
	if left.StartupMS != nil || right.StartupMS != nil {
		row("Startup", formatDebugRequestTiming(left.StartupMS), formatDebugRequestTiming(right.StartupMS))
	}
	if left.GuestMS != nil || right.GuestMS != nil {
		row("Guest execution", formatDebugRequestTiming(left.GuestMS), formatDebugRequestTiming(right.GuestMS))
	}
}

func renderDebugIncompleteTimingEvidence(w io.Writer, missing []string) {
	if len(missing) > 0 {
		timings := strings.ReplaceAll(strings.Join(missing, ", "), "_", " ")
		_, _ = fmt.Fprintf(w, "    Incomplete timing evidence  %s\n", timings)
	}
}

func renderDebugLatencyInspectAction(w io.Writer, app, label string, sample *mcpmanagement.RouteLatencyRequest) {
	if command := debugRequestHandoffCommand(app, sample.Inspect); command != "" {
		_, _ = fmt.Fprintf(w, "    Inspect %s  %s\n", label, command)
	}
}

func formatDebugRequestTiming[T int | int64](ms *T) string {
	if ms == nil {
		return "unavailable"
	}
	return fmt.Sprintf("%d ms", *ms)
}

func renderDebugSlowRequest(w io.Writer, sample *mcpmanagement.RouteLatencyRequest, indent string) {
	_, _ = fmt.Fprintf(w, "%sSlow request  HTTP %d · %d ms retained latency\n", indent, sample.HTTPStatus, sample.RetainedLatencyMS)
	detailIndent := indent + "  "
	if sample.StartupMS != nil {
		_, _ = fmt.Fprintf(w, "%sStartup  %d ms\n", detailIndent, *sample.StartupMS)
	}
	if sample.GuestMS != nil {
		_, _ = fmt.Fprintf(w, "%sGuest execution  %d ms retained\n", detailIndent, *sample.GuestMS)
	}
	if sample.Dependency != "" {
		_, _ = fmt.Fprintf(w, "%sSlowest retained dependency  %s · %.2f ms\n", detailIndent, sample.Dependency, sample.DependencyMS)
	}
	if sample.SpansTruncated {
		_, _ = fmt.Fprintln(w, detailIndent+"Retained span evidence was truncated.")
	}
}

func renderDebugRouteInvestigationLead(w io.Writer, app string, lead *mcpmanagement.RouteInvestigationLead) string {
	if lead == nil {
		return ""
	}
	_, _ = fmt.Fprintf(w, "  Where to look first  %s\n    %s\n", lead.Label, lead.Summary)
	if change := lead.DriverChange; change != nil {
		_, name, _ := strings.Cut(change.Name, "/")
		_, _ = fmt.Fprintf(w, "    Release diff recorded %s %s → %s.\n", name, change.From, change.To)
	}
	command := debugRequestHandoffCommand(app, lead.Inspect)
	if command != "" {
		_, _ = fmt.Fprintf(w, "    Inspect request  %s\n", command)
	}
	return command
}

func renderDebugRouteRequestComparison(w io.Writer, app string, comparison *mcpmanagement.RouteRequestComparison, leadCommand string) string {
	if comparison == nil {
		return ""
	}
	_, _ = fmt.Fprintf(w, "  Compare with a successful request\n    %s\n", comparison.Summary)
	if comparison.Failed == nil || comparison.Successful == nil {
		return ""
	}
	failed, successful := comparison.Failed, comparison.Successful
	row := func(label, a, b string) {
		_, _ = fmt.Fprintf(w, "    %-16s  %-27s  %s\n", label, a, b)
	}
	row("", "Failed request", "Successful request")
	row("HTTP status", fmt.Sprint(failed.HTTPStatus), fmt.Sprint(successful.HTTPStatus))
	if failed.ColdBoot != successful.ColdBoot {
		row("Cold boot", fmt.Sprint(failed.ColdBoot), fmt.Sprint(successful.ColdBoot))
	}
	row("Guest execution", comparedRouteOutcome(failed.GuestOutcome), comparedRouteOutcome(successful.GuestOutcome))
	for _, dep := range comparison.Dependencies {
		row(dep.Label, comparedRouteDependency(dep.Failed), comparedRouteDependency(dep.Successful))
	}
	failedCommand := debugRequestHandoffCommand(app, failed.Inspect)
	if failedCommand != "" && failedCommand != leadCommand {
		_, _ = fmt.Fprintf(w, "    Inspect failed      %s\n", failedCommand)
	}
	if command := debugRequestHandoffCommand(app, successful.Inspect); command != "" {
		_, _ = fmt.Fprintf(w, "    Inspect successful  %s\n", command)
	}
	return failedCommand
}

func comparedRouteOutcome(outcome string) string {
	switch outcome {
	case "":
		return "Unavailable"
	case "unreported":
		return "Status unavailable"
	case "ok":
		return "Completed"
	default:
		return strings.ReplaceAll(outcome, "_", " ")
	}
}

func comparedRouteDependency(dep *mcpmanagement.RouteDependencyObservation) string {
	if dep == nil {
		return "Unavailable"
	}
	value := comparedRouteOutcome(dep.Outcome)
	if dep.MaxDurationMS > 0 {
		value += fmt.Sprintf(" · %.2f ms", dep.MaxDurationMS)
		if dep.Calls > 1 {
			value += " max"
		}
	}
	if dep.Calls > 1 {
		value += fmt.Sprintf(" (%d calls)", dep.Calls)
	}
	return value
}

func writeDebugIncidentBundle(destination debugBundleOutput, bundle debugIncidentBundle) error {
	output := destination.path
	if output == "" || output == "-" {
		return writeJSONTo(osStdout, bundle)
	}
	b, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	if err := destination.save(append(b, '\n')); err != nil {
		return err
	}
	if jsonOutput {
		return writeJSONTo(osStdout, map[string]any{
			"path":           output,
			"schema_version": bundle.SchemaVersion,
			"request_id":     bundle.Request.ID,
		})
	}
	PrintOK(osStdout, "Wrote redacted debugger bundle for request %s to %s.", bundle.Request.ID, output)
	return nil
}

// debugBundleEvidence drops what the bundle's redaction profile excludes but
// request evidence carries for the app's owner: log message text (redacted
// only by pattern, so names and free text remain) and each span's database
// statement. Log timing and levels, normalized query patterns and dependency
// timings stay, as in the MCP incident bundle.
func debugBundleEvidence(evidence api.DebugRequestEvidenceResponse) api.DebugRequestEvidenceResponse {
	logs := make([]api.DebugEvidenceLogLine, len(evidence.Logs))
	for i, line := range evidence.Logs {
		line.Message = ""
		logs[i] = line
	}
	evidence.Logs = logs
	spans := make([]api.DebugTelemetrySpan, len(evidence.Spans))
	for i, span := range evidence.Spans {
		span.DBStatement = ""
		spans[i] = span
	}
	evidence.Spans = spans
	return evidence
}

// writeDebugIncidentBundleFile keeps the bundle owner-readable even when a
// caller reuses an existing path whose previous mode was broader than 0600.
func writeDebugIncidentBundleFile(path string, data []byte) error {
	return writeProjectManifestAtomic(path, data, 0o600)
}
