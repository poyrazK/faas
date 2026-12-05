package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdRoutesCompare(args []string) int {
	flags, positional := splitArgsForFlags(args, "fail-on-regression", "fail-on-incomplete", "save-verdict", "save-review", "require-current", "budgeted")
	fs := newFlagSet("routes compare", flag.ContinueOnError)
	route := fs.String("route", "", "exact METHOD /path route label")
	opts := api.RouteTrafficOptions{ComparePrevious: true}
	fs.StringVar(&opts.Environment, "environment", "", "registered environment such as staging or production")
	fs.StringVar(&opts.Scope, "scope", "", "default lane for a standalone app")
	fs.StringVar(&opts.Since, "since", "24h", "lookback duration or RFC3339 start")
	fs.StringVar(&opts.Until, "until", "", "RFC3339 window end")
	baseline := fs.String("baseline", "", "baseline deployment UUID")
	candidate := fs.String("candidate", "", "candidate deployment UUID")
	failOnRegression := fs.Bool("fail-on-regression", false, "exit 1 when the advisory release verdict is Regressed")
	failOnIncomplete := fs.Bool("fail-on-incomplete", false, "exit 1 when the release review lacks comparison evidence")
	saveVerdict := fs.Bool("save-verdict", false, "save the exact verdict and emit the saved artifact with --json")
	saveReview := fs.Bool("save-review", false, "save the budgeted route review and emit the saved artifact with --json")
	requireCurrent := fs.Bool("require-current", false, "revalidate saved evidence against current budgets and telemetry")
	evidenceDigest := fs.String("evidence-sha256", "", "pin --save-review to a digest from an exact window and release pair")
	budgeted := fs.Bool("budgeted", false, "review all routes with a budget for one candidate release")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	checks := routeReleaseChecks{failOnRegression: *failOnRegression, failOnIncomplete: *failOnIncomplete, requireCurrent: *requireCurrent}
	method, path, _ := strings.Cut(strings.TrimSpace(*route), " ")
	opts.Method, opts.Path = strings.ToUpper(method), path
	if len(positional) != 1 || !validCLISlug(positional[0]) || (!*budgeted && (method == "" || !strings.HasPrefix(path, "/"))) {
		PrintUsage(osStderr, "usage: gregale api route compare APP (--route 'GET /path' | --budgeted --candidate ID [--save-review]) [--environment ENV | --scope default] [--baseline ID] [--since 24h] [--until RFC3339] [--fail-on-incomplete]", "cli")
		return 1
	}
	if (opts.Scope != "" && (opts.Scope != "default" || opts.Environment != "")) ||
		(opts.Environment != "" && !api.ValidProjectEnvironmentSlug(opts.Environment)) {
		return printErr("Invalid route comparison scope", errors.New("use --environment with a registered environment slug or --scope default"))
	}
	if *evidenceDigest != "" && (!*budgeted || !*saveReview || !validSavedRouteReviewDigest(*evidenceDigest)) {
		return printErr("Invalid review digest", errors.New("provide a lowercase SHA256 digest with --budgeted --save-review"))
	}
	if *requireCurrent && !*saveReview && !*saveVerdict {
		return printErr("Invalid route comparison", errors.New("--require-current requires --save-review or --save-verdict"))
	}
	if *budgeted {
		if *route != "" || *saveVerdict {
			return printErr("Invalid route release review", errors.New("--route and --save-verdict apply to single-route comparisons"))
		}
		if !canonicalRouteHealthID(*candidate) ||
			(*baseline != "" && (!canonicalRouteHealthID(*baseline) || *baseline == *candidate)) ||
			(opts.Scope == "" && opts.Environment == "") {
			return printErr("Invalid route release review", errors.New("--budgeted needs --candidate and --environment or --scope default. Use --baseline to select a different release"))
		}
		explicitSince := false
		fs.Visit(func(f *flag.Flag) {
			explicitSince = explicitSince || f.Name == "since"
		})
		return cmdRouteReleaseReview(positional[0], *candidate, api.RouteReleaseReviewOptions{
			Scope: opts.Scope, Environment: opts.Environment, Since: opts.Since, Until: opts.Until, BaselineDeployment: *baseline,
		}, checks, explicitSince, *saveReview, *evidenceDigest)
	}
	if *saveReview {
		return printErr("Invalid route release review", errors.New("--save-review requires --budgeted"))
	}
	releaseMode := *baseline != "" || *candidate != ""
	if *failOnRegression && !releaseMode {
		return printErr("Invalid route comparison", errors.New("--fail-on-regression requires --baseline and --candidate"))
	}
	if *failOnIncomplete && !releaseMode {
		return printErr("Invalid route comparison", errors.New("--fail-on-incomplete requires --baseline and --candidate or --budgeted --candidate"))
	}
	if *saveVerdict && !releaseMode {
		return printErr("Invalid route comparison", errors.New("--save-verdict requires --baseline and --candidate"))
	}
	if releaseMode && (!canonicalRouteHealthID(*baseline) || !canonicalRouteHealthID(*candidate) ||
		*baseline == *candidate || (opts.Environment == "" && opts.Scope == "")) {
		return printErr("Invalid release comparison", errors.New("provide two distinct deployment UUIDs and select --environment or --scope default"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if releaseMode {
		return cmdRouteReleaseComparison(context.Background(), client, positional[0], api.RouteReleaseOptions{
			RouteTrafficOptions: opts, BaselineDeployment: *baseline, CandidateDeployment: *candidate,
		}, checks, *saveVerdict)
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.RouteCheckTimeout)
	defer cancel()
	report, err := client.GetAppRouteTraffic(ctx, positional[0], opts)
	if err != nil {
		return printErr("Could not compare route traffic", err)
	}
	if err := validateRouteComparison(report, opts); err != nil {
		return printErr("Invalid route comparison response", err)
	}
	if jsonOutput {
		if report.TelemetryComplete == nil || !*report.TelemetryComplete {
			report.Requests, report.ErrorRatePct, report.P95MS, report.LastObservedAt = nil, nil, nil, nil
		}
		previous := report.Previous
		if previous.TelemetryComplete == nil || !*previous.TelemetryComplete {
			previous.Requests, previous.ErrorRatePct, previous.P95MS = nil, nil, nil
		}
		return jsonOut(writeJSON(report))
	}
	renderRouteComparison(osStdout, positional[0], report)
	return 0
}

func validateRouteComparison(report api.RouteTraffic, opts api.RouteTrafficOptions) error {
	scope := opts.Environment
	if scope == "" {
		scope = opts.Scope
	}
	if report.AppID == "" || report.Scope != scope || report.Method != opts.Method || report.Path != opts.Path ||
		(report.EnvironmentID != "") != (opts.Environment != "") {
		return errors.New("response does not identify the requested route and scope")
	}
	previous := report.Previous
	if previous == nil || report.From.IsZero() || !report.Until.After(report.From) || previous.From.IsZero() ||
		!previous.Until.Equal(report.From) || previous.Until.Sub(previous.From) != report.Until.Sub(report.From) {
		return errors.New("server did not return adjacent equal-length comparison windows")
	}
	return nil
}

func renderRouteComparison(w io.Writer, app string, report api.RouteTraffic) {
	scope := report.Scope
	if scope == "" {
		scope = "all environments"
	}
	previous := report.Previous
	_, _ = fmt.Fprintf(w, "%s %s on %s (%s)\n", report.Method, previewReportText(report.Path), app, scope)
	_, _ = fmt.Fprintf(w, "Current   %s to %s\n", report.From.Format(time.RFC3339Nano), report.Until.Format(time.RFC3339Nano))
	_, _ = fmt.Fprintf(w, "Previous  %s to %s\n\n", previous.From.Format(time.RFC3339Nano), previous.Until.Format(time.RFC3339Nano))
	current := api.RouteTrafficWindow{TelemetryComplete: report.TelemetryComplete, Requests: report.Requests, ErrorRatePct: report.ErrorRatePct, P95MS: report.P95MS}
	renderRouteComparisonTable(w, "Current", "Previous", current, *previous)
}

func renderRouteComparisonTable(w io.Writer, leftLabel, rightLabel string, left, right api.RouteTrafficWindow) {
	table := tabwriter.NewWriter(w, 0, 4, 3, ' ', 0)
	_, _ = fmt.Fprintf(table, "Metric\t%s\t%s\n", leftLabel, rightLabel)
	leftKnown := left.TelemetryComplete != nil && *left.TelemetryComplete
	rightKnown := right.TelemetryComplete != nil && *right.TelemetryComplete
	_, _ = fmt.Fprintf(table, "Requests\t%s\t%s\n", comparisonMetric(leftKnown, left.Requests, "%d"), comparisonMetric(rightKnown, right.Requests, "%d"))
	_, _ = fmt.Fprintf(table, "HTTP error rate\t%s\t%s\n", comparisonMetric(leftKnown, left.ErrorRatePct, "%.2f%%"), comparisonMetric(rightKnown, right.ErrorRatePct, "%.2f%%"))
	_, _ = fmt.Fprintf(table, "p95 latency\t%s\t%s\n", comparisonMetric(leftKnown, left.P95MS, "%d ms"), comparisonMetric(rightKnown, right.P95MS, "%d ms"))
	_ = table.Flush()
	if !leftKnown || !rightKnown {
		_, _ = fmt.Fprintln(w, "\nTelemetry coverage is unconfirmed for at least one window.")
	}
}

func cmdRouteReleaseComparison(ctx context.Context, client *api.Client, slug string, opts api.RouteReleaseOptions, checks routeReleaseChecks, saveVerdict bool) int {
	readCtx, cancelRead := context.WithTimeout(ctx, api.RouteCheckTimeout)
	report, err := client.GetAppRouteReleases(readCtx, slug, opts)
	cancelRead()
	if err != nil {
		return printErr("Could not compare releases", err)
	}
	scope := opts.Environment
	if scope == "" {
		scope = opts.Scope
	}
	pair := report.Comparison
	if report.AppID == "" || report.Scope != scope || report.Method != opts.Method || report.Path != opts.Path ||
		(report.EnvironmentID != "") != (opts.Environment != "") || pair == nil ||
		pair.BaselineDeployment != opts.BaselineDeployment || pair.CandidateDeployment != opts.CandidateDeployment ||
		report.From.IsZero() || !report.Until.After(report.From) ||
		!pair.Baseline.From.Equal(report.From) || !pair.Baseline.Until.Equal(report.Until) ||
		!pair.Candidate.From.Equal(report.From) || !pair.Candidate.Until.Equal(report.Until) {
		return printErr("Invalid release comparison response", errors.New("response did not match the selected releases, route, scope and shared window"))
	}
	requestedEnd := opts.Until
	if requestedEnd == "" {
		// For an exact route comparison, the API chooses the end before
		// resolving a duration lookback against it.
		requestedEnd = report.Until.Format(time.RFC3339Nano)
	}
	if err := checks.validateWindow(opts.Since, requestedEnd, report.From, report.Until); err != nil {
		return printErr("Release comparison window changed", err)
	}
	var output any = report
	savedDigest := ""
	if saveVerdict {
		if pair.Verdict == nil || pair.EvidenceSHA256 == "" {
			return printErr("Could not save route verdict", errors.New("the selected window has no savable verdict"))
		}
		opts.Since = report.From.UTC().Format(time.RFC3339Nano)
		opts.Until = report.Until.UTC().Format(time.RFC3339Nano)
		saveCtx, cancelSave := context.WithTimeout(ctx, api.RouteCheckTimeout)
		saved, err := client.SaveAppRouteReleaseVerdict(saveCtx, slug, opts, api.SaveRouteReleaseVerdictRequest{
			EvidenceSHA256: pair.EvidenceSHA256, RequireCurrent: checks.revalidateSave(),
		})
		cancelSave()
		if err != nil {
			return printErr("Could not save route verdict", err)
		}
		evidence := saved.Evidence
		if saved.EvidenceSHA256 != pair.EvidenceSHA256 || evidence.AppID != report.AppID || evidence.Scope != report.Scope ||
			evidence.EnvironmentID != report.EnvironmentID || evidence.Method != report.Method || evidence.Path != report.Path ||
			!evidence.From.Equal(report.From) || !evidence.Until.Equal(report.Until) ||
			evidence.Comparison.BaselineDeployment != pair.BaselineDeployment ||
			evidence.Comparison.CandidateDeployment != pair.CandidateDeployment || evidence.Comparison.Verdict == nil {
			return printErr("Invalid saved route verdict", errors.New("the artifact did not match the selected comparison"))
		}
		output, savedDigest = saved, saved.EvidenceSHA256
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(output)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "%s %s on %s (%s)\n", report.Method, previewReportText(report.Path), slug, scope)
		_, _ = fmt.Fprintf(osStdout, "Window    %s to %s\n", report.From.Format(time.RFC3339Nano), report.Until.Format(time.RFC3339Nano))
		_, _ = fmt.Fprintf(osStdout, "Baseline  %s\nCandidate %s\n\n", pair.BaselineDeployment, pair.CandidateDeployment)
		renderRouteComparisonTable(osStdout, "Baseline", "Candidate", pair.Baseline, pair.Candidate)
		renderRouteReleaseVerdict(osStdout, pair.Verdict)
		if savedDigest != "" {
			_, _ = fmt.Fprintf(osStdout, "Saved verdict  %s\n", savedDigest)
		}
	}
	if checks.failOnIncomplete && !routeReleaseEvidenceComplete(pair.Verdict) {
		return 1
	}
	if checks.failOnRegression && pair.Verdict != nil && pair.Verdict.Status == "regressed" {
		return 1
	}
	return 0
}

func renderRouteReleaseVerdict(w io.Writer, verdict *api.RouteReleaseVerdict) {
	if verdict == nil {
		_, _ = fmt.Fprintln(w, "\nAdvisory verdict  Unknown (verdict unavailable)")
		return
	}
	_, _ = fmt.Fprintf(w, "\nAdvisory verdict  %s (%s)\n", routeReleaseVerdictLabel(verdict.Status),
		previewReportText(strings.ReplaceAll(verdict.Reason, "_", " ")))
	if verdict.Reason == "insufficient_shared_minutes" {
		if verdict.MinimumSharedMinutes > 0 {
			_, _ = fmt.Fprintf(w, "%d of %d shared settled minutes.\n", verdict.SharedMinutes, verdict.MinimumSharedMinutes)
		}
		_, _ = fmt.Fprintln(w, "Choose a window in which both releases served traffic.")
	} else if verdict.SharedMinutes > 0 {
		_, _ = fmt.Fprintf(w, "%d shared settled minutes, %s baseline requests, %s candidate requests\n",
			verdict.SharedMinutes, comparisonMetric(true, verdict.BaselineRequests, "%d"),
			comparisonMetric(true, verdict.CandidateRequests, "%d"))
	}
	switch verdict.Reason {
	case "telemetry_unavailable":
		renderRouteVerdictCoverage(w, verdict.TelemetryGaps)
	case "telemetry_unattributed":
		_, _ = fmt.Fprintln(w, "Some requests lack a deployment ID. Check deployment attribution for this route.")
	case "telemetry_route_unknown":
		_, _ = fmt.Fprintln(w, "Some requests lack a route label. The selected route's evidence is incomplete.")
	case "telemetry_admission_unknown":
		_, _ = fmt.Fprintln(w, "Some requests lack an admission timestamp. Select a window collected by gateways that report request admission time.")
	}
	for _, signal := range verdict.Signals {
		label, unit, deltaUnit := "p95 latency", " ms", " ms"
		if signal.Metric == "server_error_rate_pct" {
			label, unit, deltaUnit = "5xx error rate", "%", " pp"
		}
		if signal.Reason == "insufficient_latency_shared_minutes" {
			_, _ = fmt.Fprintf(w, "  %s  Unknown (fewer than %d shared minutes with latency samples).\n", label, api.RouteHealthWindows)
			continue
		}
		if signal.Reason == "insufficient_requests" {
			if signal.Metric == "p95_ms" {
				_, _ = fmt.Fprintf(w, "  %s  Unknown (budget %.2f%s). Collect at least %d latency samples per release.\n",
					label, signal.Threshold, unit, signal.MinimumRequests)
				continue
			}
			_, _ = fmt.Fprintf(w, "  %s  Unknown (budget %.2f%s, baseline %s of %d requests, candidate %s of %d requests). Inspect a window with larger samples.\n",
				label, signal.Threshold, unit, comparisonMetric(true, verdict.BaselineRequests, "%d"), signal.MinimumRequests,
				comparisonMetric(true, verdict.CandidateRequests, "%d"), signal.MinimumRequests)
			continue
		}
		if signal.Reason == "insufficient_weighted_support" {
			_, _ = fmt.Fprintf(w, "  %s  Unknown (budget %.2f%s). Collect more samples from both releases in the busiest shared minutes.\n",
				label, signal.Threshold, unit)
			continue
		}
		format := "%.2f" + strings.ReplaceAll(unit, "%", "%%")
		_, _ = fmt.Fprintf(w, "  %s  %s (budget %.2f%s, baseline %s, candidate %s, change %s, minimum %d per release)\n",
			label, routeReleaseVerdictLabel(signal.Status), signal.Threshold, unit,
			comparisonMetric(true, signal.Baseline, format),
			comparisonMetric(true, signal.Candidate, format),
			comparisonMetric(true, signal.Delta, "%+.2f"+deltaUnit), signal.MinimumRequests)
		if signal.Reason == "candidate_exceeds_budget_without_regression" {
			_, _ = fmt.Fprintln(w, "    The candidate remains over budget with a flat or improved result.")
		}
	}
}

func renderRouteVerdictCoverage(w io.Writer, gaps []string) {
	if len(gaps) == 0 {
		_, _ = fmt.Fprintln(w, "Check telemetry coverage for the selected window.")
		return
	}
	seen := make(map[string]bool, len(gaps))
	for _, gap := range gaps {
		message := "Telemetry coverage could not be confirmed. Check coverage or inspect another window."
		switch gap {
		case "telemetry_ingestion_pending":
			message = "Request telemetry is still settling. Rerun the comparison after ingestion catches up."
		case "telemetry_window_incomplete":
			message = "The selected window has a telemetry gap. Choose a fully covered window."
		}
		if !seen[message] {
			_, _ = fmt.Fprintln(w, message)
			seen[message] = true
		}
	}
}

func routeReleaseVerdictLabel(status string) string {
	switch status {
	case "regressed":
		return "Regressed"
	case "within_policy":
		return "Within policy"
	default:
		return "Unknown"
	}
}

func comparisonMetric[T int64 | int32 | float64](known bool, value *T, format string) string {
	if !known || value == nil {
		return "Unknown"
	}
	return fmt.Sprintf(format, *value)
}
