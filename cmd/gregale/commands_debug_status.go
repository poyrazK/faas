package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

type debugStatusReceipt struct {
	*api.DebugStatusResponse
	App         string                            `json:"app"`
	Scope       string                            `json:"scope"`
	Assessment  *api.AppHealthResponse            `json:"assessment,omitempty"`
	Triage      api.AppHealthTriage               `json:"triage"`
	Next        *mcpmanagement.Recovery           `json:"next,omitempty"`
	NextCommand string                            `json:"next_command,omitempty"`
	Routes      *mcpmanagement.DebugRouteFindings `json:"routes,omitempty"`
}

var debugStatusValueFlags = map[string]bool{"app": true, "environment": true, "since": true, "incident-dir": true, "root": true}

func usesSavedDebugIncidentStatus(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "incident-dir", "latest", "root":
			return true
		}
		if !inline && debugStatusValueFlags[name] {
			i++
		}
	}
	return false
}

// cmdDebugStatus reads current serving evidence, with historical debugger
// details on request or as a fallback for older default-scope servers.
func cmdDebugStatus(args []string) int {
	fs := newFlagSet("debug status", flag.ContinueOnError)
	selector := addDebugIncidentSelector(fs)
	since := fs.String("since", "", "lookback window (default 1h; e.g. 30m, 24h)")
	routes := fs.Bool("routes", false, "show recurring 5xx by serving route")
	flagArgs, positional := normalizeDebugFlagArgs(args, debugStatusValueFlags)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if usesSavedDebugIncidentStatus(args) {
		if !selector.latest && selector.directory != "" && (fs.NFlag() != 1 || len(positional) != 0) {
			return printErr("Invalid incident status options", errors.New("use --incident-dir DIR on its own to read saved incident status"))
		}
		if len(positional) != 0 {
			return printErr("Invalid incident status options", errors.New("use --app SLUG with --latest to select an app"))
		}
		var liveFlag string
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "routes" || f.Name == "since" {
				liveFlag = f.Name
			}
		})
		if liveFlag != "" {
			return printErr("Invalid incident status options", fmt.Errorf("--%s is only available for live app status", liveFlag))
		}
		if err := selector.validate(fs); err != nil {
			return printErr("Invalid incident status options", err)
		}
		return cmdDebugIncidentStatus(*selector)
	}
	positional, err := mergeAppFlag(positional, selector.app, 1)
	if err != nil {
		return printErr("Invalid app", err)
	}
	if len(positional) > 1 {
		PrintUsage(os.Stderr, "usage: gregale debug status [<slug>] [--environment ENV] [--since D] [--routes]", debugCmdDocsTopic)
		return 1
	}
	slug, environment, err := resolveDebugAppScope(positional, selector.environment)
	if err != nil {
		return printErr("Could not resolve debug target", err)
	}
	if *since != "" && environment != "" {
		return printErr("Invalid lookback", fmt.Errorf("--since reads historical debugger evidence in the default scope"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	receipt := debugStatusReceipt{App: slug, Scope: appHealthScope(environment)}
	health, healthErr := readAppHealth(ctx, client, slug, environment)
	if healthErr == nil && health.Scope != receipt.Scope {
		return printErr("Could not get app health", fmt.Errorf("API returned scope %q, expected %q", health.Scope, receipt.Scope))
	}
	// Retain the original JSON fields on servers with historical evidence.
	if environment == "" && (healthErr != nil || *since != "" || jsonOutput) {
		details, err := client.GetAppDebugStatus(ctx, slug, *since)
		if err == nil {
			receipt.DebugStatusResponse = &details
		} else if *since != "" {
			return printErr("Could not get historical debugger evidence", err)
		}
	}
	if healthErr != nil && receipt.DebugStatusResponse == nil {
		return printErr("Could not get app health", healthErr)
	}
	now := time.Now()
	receipt.Triage = health.CurrentTriage(now)
	if healthErr == nil {
		health.Triage = &receipt.Triage
		receipt.Assessment = &health
	}
	receipt.Next, receipt.NextCommand = debugStatusHandoff(slug, receipt.Triage)
	if *routes {
		report := mcpmanagement.DiscoverDebugRoutes(ctx, client, slug, environment, health)
		for i := range report.Findings {
			row := &report.Findings[i]
			if row.Status == "failing" {
				row.NextCommand = captureDebugRouteCommand(slug, environment, row.Route,
					report.WindowEnd.UTC().Format(time.RFC3339), report.ServingDeploymentIDs, health.EnvironmentID, "")
			}
		}
		receipt.Routes = &report
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	renderDebugStatusReceipt(osStdout, receipt)
	return 0
}

// resolveDebugAppScope is shared by status and the scoped incident export.
// Explicit app targets keep the default scope unless an environment is supplied.
func resolveDebugAppScope(positional []string, environment string) (string, string, error) {
	var slug string
	if len(positional) > 0 {
		slug = positional[0]
	}
	if slug == "" {
		var err error
		slug, err = resolveRequiredAppSlug("")
		if err != nil {
			return "", "", fmt.Errorf("could not resolve app (pass --app): %w", err)
		}
		environment, err = resolveEnvironmentFlagOrContext(environment)
		if err != nil {
			return "", "", fmt.Errorf("could not resolve environment: %w", err)
		}
	}
	if environment == api.DefaultEnvScope {
		environment = ""
	}
	return slug, environment, nil
}

func debugStatusHandoff(slug string, triage api.AppHealthTriage) (*mcpmanagement.Recovery, string) {
	target := triage.Next
	if target == nil {
		return nil, ""
	}
	command := deployRecoveryCLI()
	switch target.Kind {
	case api.AppHealthInspectRequest:
		if next := mcpmanagement.RequestEvidenceRecovery(slug, target.RequestID); next != nil {
			return next, command + " debug requests inspect -- " + recoveryArgument(slug) + " " + recoveryArgument(target.RequestID)
		}
	case api.AppHealthInspectBuild:
		if target.DeploymentID != "" {
			next := mcpmanagement.DeploymentBuildLogsRecovery(target.DeploymentID)
			return &next, command + " logs " + recoveryArgument(slug) + " --deployment " + recoveryArgument(target.DeploymentID)
		}
	}
	return nil, ""
}

func renderDebugStatusReceipt(w io.Writer, receipt debugStatusReceipt) {
	_, _ = fmt.Fprintf(w, "%s (%s) — %s\n", receipt.App, receipt.Scope, receipt.Triage.Summary)
	if receipt.Triage.ObservedAt != "" {
		_, _ = fmt.Fprintf(w, "  Observed  %s\n", receipt.Triage.ObservedAt)
	}
	if a := receipt.Assessment; a != nil && receipt.Triage.Code != "stale" && receipt.Triage.Code != "unavailable" {
		if len(a.ServingDeploymentIDs) > 0 {
			_, _ = fmt.Fprintf(w, "  Serving   %s\n", strings.Join(a.ServingDeploymentIDs, ", "))
		}
		if a.LatestDeploymentID != "" {
			_, _ = fmt.Fprintf(w, "  Latest    %s\n", a.LatestDeploymentID)
		}
	}
	if receipt.NextCommand != "" {
		_, _ = fmt.Fprintf(w, "  Next      %s\n", receipt.NextCommand)
	}
	if receipt.Routes != nil {
		renderDebugRouteFindings(w, *receipt.Routes)
	}
	if receipt.DebugStatusResponse != nil {
		_, _ = fmt.Fprintln(w, "\nHistorical debugger evidence")
		renderDebugStatusDetails(w, receipt.App, *receipt.DebugStatusResponse)
	}
}

func debugScopedCommand(subcommand, environment string) string {
	command := deployRecoveryCLI() + " debug " + subcommand
	if environment != "" {
		command += " --environment " + recoveryArgument(environment)
	}
	return command
}

func captureDebugRouteCommand(slug, environment string, route api.DebugRouteSelector, end string, serving []string, environmentID, startupGroup string) string {
	command := debugScopedCommand("bundle", environment) + " --route " + recoveryArgument(route.Method+" "+route.Path) +
		" --window-end " + recoveryArgument(end) + " --serving-releases " + recoveryArgument(strings.Join(serving, ","))
	if environment != "" {
		command += " --finding-environment-id " + recoveryArgument(environmentID)
	}
	if startupGroup != "" {
		command += " --signal latency --startup-group " + recoveryArgument(startupGroup)
	}
	return command + " -- " + recoveryArgument(slug)
}

func renderDebugRouteFindings(w io.Writer, report mcpmanagement.DebugRouteFindings) {
	_, _ = fmt.Fprintf(w, "\nRoutes — %s\n  %s\n", strings.ReplaceAll(report.Status, "_", " "), report.Summary)
	if report.WindowEnd != nil {
		_, _ = fmt.Fprintf(w, "  Window    %s to %s\n", report.WindowStart.Format(time.RFC3339), report.WindowEnd.Format(time.RFC3339))
	}
	for _, row := range report.Findings {
		_, _ = fmt.Fprintf(w, "  %s %s  %d/%d 5xx — %s\n", row.Route.Method, row.Route.Path, row.ServerErrors, row.RequestCount,
			strings.ReplaceAll(row.Status, "_", " "))
		if row.NextCommand != "" {
			_, _ = fmt.Fprintf(w, "    %s\n", row.NextCommand)
		} else {
			_, _ = fmt.Fprintf(w, "    %s\n", strings.ReplaceAll(row.Reason, "_", " "))
		}
	}
	if report.AttributionIncomplete && report.Status == "failing_routes" {
		_, _ = fmt.Fprintln(w, "  Some requests could not be attributed to a route.")
	}
	if report.Truncated {
		_, _ = fmt.Fprintf(w, "  Showing the first %d findings.\n", len(report.Findings))
	}
}

// cmdDebugRollout explains why the app's newest canary rollout (or
// --deployment-id) was rolled back or is held, with the evidence behind it.
func cmdDebugRollout(args []string) int {
	fs := newFlagSet("debug rollout", flag.ContinueOnError)
	deploymentID := fs.String("deployment-id", "", "deployment to explain (default: the newest canary rollout)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"deployment-id": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug explain [--release UUID] <slug>", debugCmdDocsTopic)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugRollout(context.Background(), positional[0], *deploymentID)
	if err != nil {
		return printErr("Could not explain the rollout", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugRollout(osStdout, positional[0], resp)
	return 0
}

func renderDebugStatusDetails(w io.Writer, slug string, resp api.DebugStatusResponse) {
	_, _ = fmt.Fprintf(w, "%s: %s\n  %s\n\n", slug, strings.ReplaceAll(resp.Verdict, "_", " "), resp.Headline)
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Health (last %s)\t%d requests, %d server errors, p95 %d ms\n",
		resp.Since, resp.Health.Requests, resp.Health.ServerErrors, resp.Health.P95MS)
	label := "Serving"
	for _, dep := range resp.Deployments {
		line := fmt.Sprintf("%s  %d%%", debugShortID(dep.ID), dep.TrafficPercent)
		if dep.CommitSHA != "" {
			line += "  commit " + debugShortID(dep.CommitSHA)
		}
		if dep.RolloutState == api.DebugRolloutRollingOut || dep.RolloutState == "pending" {
			line += "  (rolling out)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", label, line)
		label = ""
	}
	if resp.Rollout != nil {
		_, _ = fmt.Fprintf(tw, "Release\t%s\n", resp.Rollout.Headline)
	}
	label = "Regressions"
	for _, reg := range resp.Regressions {
		_, _ = fmt.Fprintf(tw, "%s\t%s  %s  deployment %s\n", label, reg.Route, debugRegressionSignal(reg), debugShortID(reg.DeploymentID))
		label = ""
	}
	if more := resp.RegressionsTotal - len(resp.Regressions); more > 0 {
		_, _ = fmt.Fprintf(tw, "\t... and %d more\n", more)
	}
	label = "Out of memory"
	for _, kill := range resp.OOMKills {
		_, _ = fmt.Fprintf(tw, "%s\t%s  %s  deployment %s%s\n", label, debugClock(kill.At), debugOOMPeak(kill), debugShortID(kill.DeploymentID), debugOOMOutcome(kill))
		label = ""
	}
	if more := resp.OOMKillsTotal - len(resp.OOMKills); more > 0 {
		_, _ = fmt.Fprintf(tw, "\t... and %d more\n", more)
	}
	if m := resp.MemoryPressure; m != nil {
		_, _ = fmt.Fprintf(tw, "Memory pressure\t%s\n", debugMemoryPressure(*m))
	}
	if m := resp.MemorySize; m != nil {
		_, _ = fmt.Fprintf(tw, "Memory size\tpeak %d MB of %d MB over %dh; %d MB would bill %d%% less\n",
			m.PeakMB, m.CurrentMB, m.WindowHours, m.SuggestedMB, m.SavingPercent)
	}
	if a := resp.Awake; a != nil {
		_, _ = fmt.Fprintf(tw, "Awake\t%s\n", debugAwake(*a))
	}
	label = "Recent failures"
	for _, req := range resp.RecentFailures {
		_, _ = fmt.Fprintf(tw, "%s\t%s  %s  %d  %s\n", label, debugClock(req.ReceivedAt), requestLine(req.Method, req.Route), req.Status, debugRequestRef(req))
		label = ""
	}
	// Platform spans and request logs are always recorded (gregale debug
	// trace shows them); tracing.enabled adds the app's own OTel spans. "off"
	// read as if traces were unavailable (microservices-demo, 2026-11-16).
	tracing := "platform spans and request logs on; your app's OTel spans on"
	if !resp.TracingEnabled {
		tracing = "platform spans and request logs on; your app's OTel spans off (set tracing.enabled: true to collect them)"
	}
	_, _ = fmt.Fprintf(tw, "Tracing\t%s\n", tracing)
	_ = tw.Flush()
	var memory []string
	if resp.OOMFix != "" {
		memory = strings.Split(resp.OOMFix, "\n")
	}
	if m := resp.MemoryPressure; m != nil && m.Advice != "" {
		memory = append(memory, m.Advice)
	}
	if m := resp.MemorySize; m != nil && m.Advice != "" {
		memory = append(memory, m.Advice)
	}
	if len(memory) > 0 {
		_, _ = fmt.Fprintln(w, "\nMemory:")
		for _, line := range memory {
			_, _ = fmt.Fprintf(w, "  %s\n", line)
		}
	}
	if a := resp.Awake; a != nil && a.Advice != "" {
		_, _ = fmt.Fprintf(w, "\nSleep:\n  %s\n", a.Advice)
	}
}

// debugAwake is the Awake line: the share of the window the app had an
// instance awake and, when one reason other than pausing dominated, that
// reason (ADR-20261107122928 amendment 9).
func debugAwake(a api.DebugStatusAwake) string {
	line := fmt.Sprintf("%d%% of the last %dh", a.Percent, a.WindowHours)
	switch a.Reason {
	case api.AwakeReasonRequests:
		line += "; kept awake by requests"
	case api.AwakeReasonCPU:
		line += "; kept awake by its own CPU use"
	case api.AwakeReasonNet:
		line += "; kept awake by its own network traffic"
	case api.AwakeReasonNotPaused:
		line += "; kept running by its pause setting"
	}
	return line
}

// debugMemoryPressure is the status line for the app's memory-pressure
// rollup (ADR-20261102124306 step 3).
func debugMemoryPressure(m api.DebugStatusMemory) string {
	percent := 0
	if m.TotalMB > 0 {
		percent = m.LowestAvailableMB * 100 / m.TotalMB
	}
	episodes := "1 episode"
	if m.Episodes != 1 {
		episodes = fmt.Sprintf("%d episodes", m.Episodes)
	}
	newest := m.LastAt
	if at, err := time.Parse(time.RFC3339, m.LastAt); err == nil {
		newest = at.UTC().Format("2006-01-02 15:04 UTC")
	}
	return fmt.Sprintf("available fell to %d of %d MB (%d%%), %s in the last day, newest %s",
		m.LowestAvailableMB, m.TotalMB, percent, episodes, newest)
}

func debugOOMPeak(kill api.DebugStatusOOMKill) string {
	switch {
	case kill.PeakMB > 0 && kill.PlanMB > 0:
		return fmt.Sprintf("peak %d MB, plan %d MB", kill.PeakMB, kill.PlanMB)
	case kill.PlanMB > 0:
		return fmt.Sprintf("plan %d MB", kill.PlanMB)
	}
	return "killed"
}

// debugOOMOutcome says what the kill did to its deployment: a deployment that
// was not yet live failed; a live release kept serving on a new instance.
func debugOOMOutcome(kill api.DebugStatusOOMKill) string {
	if kill.DeploymentFailed {
		return "  (deployment failed)"
	}
	return "  (instance replaced)"
}

func renderDebugRollout(w io.Writer, slug string, resp api.DebugRolloutExplanation) {
	_, _ = fmt.Fprintln(w, resp.Headline)
	if resp.DeploymentID == "" {
		return
	}
	_, _ = fmt.Fprintf(w, "Deployment %s", resp.DeploymentID)
	if resp.StableDeploymentID != "" {
		_, _ = fmt.Fprintf(w, " vs stable %s", resp.StableDeploymentID)
	}
	_, _ = fmt.Fprintln(w)
	if resp.WindowStart != "" {
		clamped := ""
		if resp.RetentionClamped {
			clamped = " (shortened to the plan's debugger retention)"
		}
		_, _ = fmt.Fprintf(w, "Window %s to %s%s\n", resp.WindowStart, resp.WindowEnd, clamped)
	}
	if d := resp.Decision; d != nil {
		_, _ = fmt.Fprintf(w, "Decision %s (%s) at step %d, %d%% traffic\n", d.Rule, d.Kind, d.Step+1, d.TrafficPercent)
	}
	if len(resp.Routes) > 0 {
		_, _ = fmt.Fprintln(w, "\nRoutes (this release vs stable):")
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "  ROUTE\tREQUESTS\tSERVER ERRORS\tP95\tSTABLE ERRORS\tSTABLE P95")
		for _, route := range resp.Routes {
			_, _ = fmt.Fprintf(tw, "  %s\t%d\t%d\t%d ms\t%d/%d\t%d ms\n", route.Route, route.CandidateRequests, route.CandidateServerErrors,
				route.CandidateP95MS, route.StableServerErrors, route.StableRequests, route.StableP95MS)
		}
		_ = tw.Flush()
	}
	if len(resp.Examples) > 0 {
		_, _ = fmt.Fprintln(w, "\nExample requests:")
		for _, req := range resp.Examples {
			_, _ = fmt.Fprintf(w, "  %s  %s  %d  %d ms  gregale debug requests inspect %s %s\n",
				debugClock(req.ReceivedAt), requestLine(req.Method, req.Route), req.Status, req.LatencyMS, slug, debugRequestRef(req))
		}
	}
	if len(resp.Regressions) > 0 {
		_, _ = fmt.Fprintln(w, "\nOpen regressions on this deployment:")
		for _, reg := range resp.Regressions {
			line := fmt.Sprintf("  %s  %s", reg.Route, debugRegressionSignal(reg))
			if dep := reg.SuspectedDependency; dep != nil && dep.Name != "" {
				line += "  suspected: " + dep.Name
			}
			_, _ = fmt.Fprintln(w, line)
		}
	}
}

// debugRegressionSignal renders what regressed: the error rate for an error
// regression, otherwise p95 against the baseline.
func debugRegressionSignal(reg api.DebugRegressionItem) string {
	if reg.Kind == "errors" || reg.Kind == "latency_and_errors" {
		return fmt.Sprintf("errors %.1f%% (was %.1f%%)", reg.ErrorRatePct, reg.ErrorRateBasePct)
	}
	return fmt.Sprintf("p95 %d ms (was %d ms)", reg.P95MS, reg.P95BaseMS)
}

// debugRequestRef is the identifier to pass to `debug requests`: the public
// request ID when known, else the telemetry row ID.
func debugRequestRef(req api.DebugTelemetryRequestItem) string {
	if req.RequestID != "" {
		return req.RequestID
	}
	return req.ID
}

func debugShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// debugClock shows the time of day from an RFC 3339 timestamp, or the raw
// value when it does not parse.
func debugClock(ts string) string {
	if i := strings.IndexByte(ts, 'T'); i >= 0 && len(ts) >= i+9 {
		return ts[i+1 : i+9]
	}
	return ts
}
