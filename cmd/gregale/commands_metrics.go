// commands_metrics.go — Move 1 PR-A: customer-facing CLI twin for
// GET /v1/apps/{slug}/metrics (issue #273 / ADR-042).
//
// The HTTP endpoint has shipped since the dashboard work (cmd/apid
// renders the same data at /dashboard/apps/{slug}), but the CLI had
// no entry point. A customer in their editor hits a 30-second
// latency regression and has to context-switch into a browser tab;
// this command lands that read in the terminal where the rest of
// the debugging already happens.
//
// Output shape mirrors the dashboard panel: range / as_of / source
// header, then a labelled block (not a table — the values are
// heterogeneous widths and labels are clearer than columns here).
//
// `--json` follows the global jsonOutput convention (json_flag.go):
// NDJSON for slices, indented JSON for scalars. The DTO is
// AppMetricsResponse (pkg/api/dto.go:1087); no client-side reshaping.
//
// Tier C extension: --account flips to GET /v1/apps/metrics (the
// account-wide rollup, issue #393) and renders the per-slug map.
// --account is mutually exclusive with the positional <slug>.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
)

// metricsCmdUsage is the top-of-failure-line shown for `gregale metrics`
// errors. Mirrors PrintUsage's docs URL convention (output.go:144) so
// the line carries the stable docs site pointer.
const metricsCmdUsage = "usage: gregale metrics <slug> [--range 5m] [--custom NAME] | --account [--range 5m] | --services [--range 1h]"

// metricsCmdDocsTopic is the docs topic slug passed to PrintUsage
// when PrintUsage emits the trailing "Docs:" row. Keeps the CLI's
// help line stable across command additions.
const metricsCmdDocsTopic = "metrics"

// cmdMetrics implements `gregale metrics <slug> [--range 5m]` and
// `gregale metrics --account [--range 5m]`. Mirrors the read shape
// of cmdDeployment (commands_deployments.go:139) — single positional
// slug + a few flags, JSON single record, human multi-line detail
// block. --account (Tier C) hits the account-wide rollup endpoint
// instead and renders one labelled block per app.
func cmdMetrics(args []string) int {
	fs := newFlagSet("metrics", flag.ContinueOnError)
	rng := fs.String("range", "5m", "time window (5m, 15m, 1h, 6h, 24h)")
	account := fs.Bool("account", false, "account-wide rollup (GET /v1/apps/metrics) — mutually exclusive with <slug>")
	services := fs.Bool("services", false, "account service map of app-to-app calls, a preview not enabled on every account (GET /v1/service-map)")
	app := fs.String("app", "", appSlugFlagUsage)
	custom := fs.String("custom", "", "show the history of one pushed custom metric (ADR-745)")
	flags, pos := splitArgsForFlags(args, "account", "services")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	// Prod hunt r92: `metric list --app X` read "list" as an app slug and
	// failed on two different apps. The read verbs are accepted as words.
	if len(pos) > 0 && (pos[0] == subList || pos[0] == "show" || pos[0] == "get") {
		pos = pos[1:]
	}
	pos, err := mergeAppFlag(pos, *app, 1)
	if err != nil {
		PrintUsage(os.Stderr, metricsCmdUsage+"\nerror: "+err.Error(), metricsCmdDocsTopic)
		return 1
	}
	if *services {
		if *account || len(pos) != 0 || *custom != "" {
			PrintUsage(os.Stderr, metricsCmdUsage, metricsCmdDocsTopic)
			return 1
		}
		// An omitted --range defers to the service map's own default (1h)
		// rather than the 5m per-app default declared above.
		serviceRange := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "range" {
				serviceRange = *rng
			}
		})
		return cmdMetricsServices(serviceRange)
	}
	if *account && (len(pos) != 0 || *custom != "") {
		PrintUsage(os.Stderr, metricsCmdUsage, metricsCmdDocsTopic)
		return 1
	}
	if !*account && len(pos) > 1 {
		PrintUsage(os.Stderr, metricsCmdUsage, metricsCmdDocsTopic)
		return 1
	}
	if !*account && len(pos) == 0 {
		slug, resolveErr := resolveReadAppTarget("")
		if resolveErr != nil {
			return readAppTargetError(resolveErr)
		}
		pos = []string{slug}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *account {
		m, err := client.GetAppsMetrics(context.Background(), *rng)
		if err != nil {
			return printErr("Could not fetch metrics", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(m))
		}
		renderAppsMetrics(osStdout, m)
		return 0
	}
	slug := pos[0]
	if *custom != "" {
		// An omitted --range defers to the history default (24h); the 5m
		// per-app default above is not a history window.
		seriesRange := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "range" {
				seriesRange = *rng
			}
		})
		return cmdMetricsCustom(client, slug, *custom, seriesRange)
	}
	m, err := client.GetAppMetrics(context.Background(), slug, *rng)
	if err != nil {
		return printErr("Could not fetch metrics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	renderAppMetrics(osStdout, slug, m)
	return 0
}

// renderAppMetrics writes the human-mode labelled block for an
// AppMetricsResponse. Mirrors the dashboard panel (cmd/apid renders
// the same fields) so a customer toggling between terminal and
// browser sees the same numbers.
//
// When Source is "degraded: <reason>" we render a one-line warning
// before the values so the customer understands the zeroes are
// real (Prometheus isn't reachable), not a bug.
func renderAppMetrics(w io.Writer, slug string, m api.AppMetricsResponse) {
	if m.Source != "" && m.Source != appmetrics.SourcePrometheus {
		_, _ = fmt.Fprintf(w, "Note: source=%s (values below are zero — Prometheus is unavailable)\n", m.Source)
	}
	// Same App/Slug pair as `gregale slo` (H5-4): the id alone named no app.
	_, _ = fmt.Fprintf(w, "App:        %s\n", m.AppID)
	if slug != "" {
		_, _ = fmt.Fprintf(w, "Slug:       %s\n", slug)
	}
	_, _ = fmt.Fprintf(w, "Range:      %s\n", m.Range)
	if m.AsOf != "" {
		_, _ = fmt.Fprintf(w, "As of:      %s\n", m.AsOf)
	}
	if m.Source != "" {
		_, _ = fmt.Fprintf(w, "Source:     %s\n", m.Source)
	}
	// Hunt 32 H32-27: this view and `metric requests` disagreed with no
	// explanation; each line now names what it counts.
	_, _ = fmt.Fprintf(w, "Requests:   %d (in window, every response the gateway served)\n", m.RequestCount)
	_, _ = fmt.Fprintf(w, "Latency:    %s\n", requestLatencyLine(m.LatencyP50MS, m.LatencyP95MS, m.LatencyP99MS))
	_, _ = fmt.Fprintf(w, "Error rate: %.2f%% (5xx and capacity 429s; other 4xx are client errors)\n", m.ErrorRatePct)
	_, _ = fmt.Fprintf(w, "Cold boot:  %.2f%% of requests\n", m.ColdStartPct)
	if m.WakeP95MS > 0 {
		if m.AppWakeSamples != nil && m.AppWakeP95MS != nil && *m.AppWakeSamples >= api.FleetWakeP95MinSamples {
			_, _ = fmt.Fprintf(w, "Wake p95:   %.0fms (this app, %d wakes)\n", *m.AppWakeP95MS, *m.AppWakeSamples)
		} else if m.WakeSamples != nil && *m.WakeSamples < api.FleetWakeP95MinSamples {
			_, _ = fmt.Fprintf(w, "Wake p95:   — (fleet-wide; %d wakes in the window, %d needed)\n", *m.WakeSamples, api.FleetWakeP95MinSamples)
		} else {
			_, _ = fmt.Fprintf(w, "Wake p95:   %.0fms (fleet-wide)\n", m.WakeP95MS)
		}
	}
}

// renderAppsMetrics writes the human-mode labelled block for an
// account-wide AppsMetricsResponse (issue #393). One range/as_of/
// source header, then one App: <slug> block per row in the Apps
// map. Sort order follows the dashboard's table view — alphabetical
// by slug — so terminal output is stable across calls.
//
// When Source is degraded we render the warning once at the top so
// every zero the operator sees below is interpreted correctly
// (Prometheus isn't reachable, not a customer app bug).
func renderAppsMetrics(w io.Writer, m api.AppsMetricsResponse) {
	if m.Source != "" && m.Source != appmetrics.SourcePrometheus {
		_, _ = fmt.Fprintf(w, "Note: source=%s (values below are zero — Prometheus is unavailable)\n", m.Source)
	}
	_, _ = fmt.Fprintf(w, "Range:      %s\n", m.Range)
	if m.AsOf != "" {
		_, _ = fmt.Fprintf(w, "As of:      %s\n", m.AsOf)
	}
	if m.Source != "" {
		_, _ = fmt.Fprintf(w, "Source:     %s\n", m.Source)
	}
	if len(m.Apps) == 0 {
		_, _ = fmt.Fprintln(w, "(no apps with metrics in window)")
		return
	}
	slugs := make([]string, 0, len(m.Apps))
	for s := range m.Apps {
		slugs = append(slugs, s)
	}
	sortStrings(slugs)
	for _, s := range slugs {
		row := m.Apps[s]
		_, _ = fmt.Fprintf(w, "\nApp:        %s\n", s)
		_, _ = fmt.Fprintf(w, "  Requests:   %d\n", row.RequestCount)
		_, _ = fmt.Fprintf(w, "  Latency:    %s\n", requestLatencyLine(row.LatencyP50MS, row.LatencyP95MS, row.LatencyP99MS))
		_, _ = fmt.Fprintf(w, "  Error rate: %.2f%%\n", row.ErrorRatePct)
		_, _ = fmt.Fprintf(w, "  Cold boot:  %.2f%% of requests\n", row.ColdStartPct)
	}
}

// printServiceMapUnavailable explains --services on an account the service map
// preview is not released to: apid answers its route as absent
// (ADR-20261023115741), and the CLI printed only "Not found: no such API
// route".
func printServiceMapUnavailable() int {
	PrintUsage(osStderr, "The service map (--services) is a preview that is not enabled for this account; run 'gregale metrics <app>' for per-app metrics", metricsCmdDocsTopic)
	return 2
}

// cmdMetricsServices implements `gregale metrics --services` (ADR-1131).
func cmdMetricsServices(rng string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	m, err := client.GetServiceMap(context.Background(), rng)
	if err != nil {
		if routeNotOffered(err) {
			return printServiceMapUnavailable()
		}
		return printErr("Could not fetch service map", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	renderServiceMap(osStdout, m)
	return 0
}

// renderServiceMap writes one line per caller → target edge in the
// server's order (busiest first), under the same range/as_of/source
// header as renderAppsMetrics.
func renderServiceMap(w io.Writer, m api.ServiceMapResponse) {
	if m.Source != "" && m.Source != appmetrics.SourcePrometheus {
		_, _ = fmt.Fprintf(w, "Note: source=%s (no edges shown — Prometheus is unavailable)\n", m.Source)
	}
	_, _ = fmt.Fprintf(w, "Range:      %s\n", m.Range)
	if m.AsOf != "" {
		_, _ = fmt.Fprintf(w, "As of:      %s\n", m.AsOf)
	}
	if m.Source != "" {
		_, _ = fmt.Fprintf(w, "Source:     %s\n", m.Source)
	}
	if len(m.Edges) == 0 {
		_, _ = fmt.Fprintln(w, "(no service-to-service calls in window)")
		return
	}
	_, _ = fmt.Fprintln(w)
	for _, e := range m.Edges {
		_, _ = fmt.Fprintf(w, "%s → %s\n", e.CallerAppSlug, e.TargetAppSlug)
		// An edge with only private TCP sessions has no HTTP calls to report.
		if e.Calls > 0 || e.TCPSessions == 0 {
			_, _ = fmt.Fprintf(w, "  Calls:      %d (errors %d, %.2f%%)\n", e.Calls, e.Errors, e.ErrorRatePct)
			if e.Calls > e.Errors {
				_, _ = fmt.Fprintf(w, "  Latency:    p50=%.1fms p95=%.1fms\n", e.LatencyP50MS, e.LatencyP95MS)
			} else {
				// Latency covers successful calls; every call here failed.
				_, _ = fmt.Fprintln(w, "  Latency:    none (no successful calls in window)")
			}
			_, _ = fmt.Fprintf(w, "  Woke:       %d calls (%.0f%%) found the target parked\n", e.ColdCalls, e.ColdCallPct)
		}
		if e.TCPSessions > 0 {
			_, _ = fmt.Fprintf(w, "  TCP:        %d sessions (errors %d, %d woke the target)\n", e.TCPSessions, e.TCPErrors, e.TCPColdSessions)
		}
		if e.WakeAheadStarted > 0 {
			_, _ = fmt.Fprintf(w, "  Wake-ahead: %d of %d restores used\n", e.WakeAheadUsed, e.WakeAheadStarted)
		}
		if e.SuggestWakeAhead {
			_, _ = fmt.Fprintf(w, "  Tip:        run `gregale app wake-ahead %s on` to restore %s while %s wakes\n", e.CallerAppSlug, e.TargetAppSlug, e.CallerAppSlug)
		}
	}
	if m.Truncated {
		_, _ = fmt.Fprintf(w, "\n(showing the %d busiest edges; quieter edges were omitted)\n", len(m.Edges))
	}
}

// sortStrings delegates to stdlib sort.Strings (pdqsort, O(n log n)).
// Extracted so renderAppsMetrics reads cleanly — the wrapper is one
// line vs. the call site's naked sort.Strings(xs) which would scan
// the diff for "why is sort imported here?"
func sortStrings(xs []string) { sort.Strings(xs) }

// throttleSuggestionsCmdUsage is the top-of-failure-line shown for
// `gregale throttle-suggestions` errors. Mirrors the metricsCmdUsage
// pattern (commands_metrics.go:39) so the help text is stable
// across command additions.
const throttleSuggestionsCmdUsage = "usage: gregale throttle-suggestions <slug> [--range 5m] [--dry-run --candidate-rps N --candidate-burst N]"

// throttleSuggestionsCmdDocsTopic is the docs topic slug appended
// when PrintUsage emits the trailing "Docs:" row.
const throttleSuggestionsCmdDocsTopic = "throttle-suggestions"

// cmdThrottleSuggestions implements
// `gregale throttle-suggestions <slug> [--range 5m]
// [--dry-run --candidate-rps N --candidate-burst N]` (ADR-091
// D20.5 amendment 5 inline + ADR-104 amendment 5, issue #881
// Phase 4 D2). The base command is the read-only recommender
// (Phase 1+2+3 behaviour, byte-identical to GET /v1/apps/{slug}/
// throttle-suggestions). --dry-run flips the server into the
// preview pass: one extra PromQL per route counts sub-windows
// where observed rate exceeded the candidate. The customer uses
// this as a guard-rail BEFORE committing a throttle rule — not
// auto-apply (the recommender remains INTENTIONALLY ADVICE-ONLY).
//
// Validation mirrors cmd/apid/handlers_metrics.go: dry_run=true
// requires a positive --candidate-rps; --candidate-burst is
// optional (defaults to 0). The CLI rejects negative values
// locally so a malformed command doesn't waste an HTTP round-trip.
func cmdThrottleSuggestions(args []string) int {
	fs := newFlagSet("throttle-suggestions", flag.ContinueOnError)
	rng := fs.String("range", appmetrics.DefaultRange, "time window ("+strings.Join(appmetrics.Ranges(), ", ")+")")
	dryRun := fs.Bool("dry-run", false, "preview pass: ask the server to count sub-windows where observed rps exceeds --candidate-rps")
	candidateRPS := fs.Float64("candidate-rps", 0, "candidate rps (required when --dry-run; positive float)")
	candidateBurst := fs.Int("candidate-burst", 0, "candidate burst (optional when --dry-run; non-negative int)")
	app := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args, "dry-run")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, *app, 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil || len(pos) != 1 {
		PrintUsage(os.Stderr, throttleSuggestionsCmdUsage, throttleSuggestionsCmdDocsTopic)
		return 1
	}
	if !appmetrics.IsValidRange(*rng) {
		PrintUsage(os.Stderr, throttleSuggestionsCmdUsage+"\nerror: --range must be one of "+strings.Join(appmetrics.Ranges(), ", "), throttleSuggestionsCmdDocsTopic)
		return 1
	}
	// Local validation — fail fast before the HTTP round-trip so a
	// malformed command doesn't burn an auth + Prometheus budget.
	if *dryRun {
		if *candidateRPS <= 0 {
			PrintUsage(os.Stderr, throttleSuggestionsCmdUsage+"\nerror: --dry-run requires --candidate-rps > 0", throttleSuggestionsCmdDocsTopic)
			return 1
		}
		if *candidateBurst < 0 {
			PrintUsage(os.Stderr, throttleSuggestionsCmdUsage+"\nerror: --candidate-burst must be >= 0", throttleSuggestionsCmdDocsTopic)
			return 1
		}
	} else {
		// Without --dry-run the candidates are ignored; warn if
		// the user set them anyway so they don't get silent
		// acceptance of a probe that produced no preview.
		if *candidateRPS > 0 || *candidateBurst > 0 {
			_, _ = fmt.Fprintln(os.Stderr, "warning: --candidate-rps / --candidate-burst are ignored without --dry-run")
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	slug := pos[0]
	resp, err := client.GetAppThrottleSuggestionsOpts(context.Background(), slug, *rng, api.ThrottleSuggestionsOpts{
		DryRun:         *dryRun,
		CandidateRPS:   *candidateRPS,
		CandidateBurst: *candidateBurst,
	})
	if err != nil {
		return printErr("Could not fetch throttle suggestions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderThrottleSuggestions(osStdout, slug, resp)
	return 0
}

// formatObservedRPS keeps a real but small rate from printing as 0.00:
// the server lists only routes with traffic, so "observed=0.00" beside a
// 1 rps suggestion read as a limit derived from nothing (Hunt 12 H12-55).
func formatObservedRPS(rps float64) string {
	if rps > 0 && rps < 0.01 {
		return "<0.01"
	}
	return fmt.Sprintf("%.2f", rps)
}

// renderThrottleSuggestions writes the human-mode labelled block
// for a ThrottleSuggestionsResponse. The recommendation slice
// mirrors the dashboard's suggestions card (route / observed /
// suggested rps / suggested burst). When DryRun=true, a "Dry-run
// preview" section follows with one line per route showing the
// would-have-rejected count + the per-consumer limitation note
// (gateway_requests_by_route_total has no per-consumer labels
// today; see ADR-104 amendment 5). Empty suggestions / empty
// preview render as "(none)" so a customer reading the output
// doesn't mistake silence for a bug.
func renderThrottleSuggestions(w io.Writer, slug string, r api.ThrottleSuggestionsResponse) {
	if r.Source != "" && r.Source != "prometheus" {
		_, _ = fmt.Fprintf(w, "Note: source=%s (values below may be zero — Prometheus is unavailable)\n", r.Source)
	}
	_, _ = fmt.Fprintf(w, "App:           %s\n", r.AppID)
	// Same App/Slug pair as `gregale metrics` (Hunt 12 H12-55).
	if slug != "" {
		_, _ = fmt.Fprintf(w, "Slug:          %s\n", slug)
	}
	_, _ = fmt.Fprintf(w, "Range:         %s\n", r.Range)
	if r.AsOf != "" {
		_, _ = fmt.Fprintf(w, "As of:         %s\n", r.AsOf)
	}
	if r.Source != "" {
		_, _ = fmt.Fprintf(w, "Source:        %s\n", r.Source)
	}
	_, _ = fmt.Fprintf(w, "Plan ceiling:  rps=%d burst=%d\n", r.PlanCeilingRPS, r.PlanCeilingBurst)
	_, _ = fmt.Fprintf(w, "Multiplier:    %.1fx\n", r.Multiplier)
	if r.RouteMetricsDisabled {
		// The flag is the app's setting, not its plan: a paid app can have
		// route metrics switched off, and the old "Free plan" note sent
		// Scale customers looking for an upgrade they already had.
		_, _ = fmt.Fprintln(w, "\nRoute metrics are off for this app, so there are no per-route suggestions.")
		_, _ = fmt.Fprintf(w, "Turn them on (Hobby, Pro and Scale plans): %s app %s --route-metrics\n", recoveryCLI(), recoveryArgument(slug))
		return
	}
	if r.RoutesCollapsed > 0 {
		// The __route_other__ series also holds every request to a path the
		// app does not declare, so an app without declared routes always
		// "exceeded" the cap (Hunt 34 H34-8). Say what the bucket holds.
		_, _ = fmt.Fprintf(w, "Other routes:  requests to undeclared paths, or to routes beyond the %d-route cap, are grouped as __route_other__ and get no suggestion\n", api.RouteMetricsPerAppCap)
	}
	if len(r.Suggestions) == 0 {
		_, _ = fmt.Fprintln(w, "\nSuggestions:   (none)")
	} else {
		_, _ = fmt.Fprintln(w, "\nSuggestions:")
		for _, s := range r.Suggestions {
			_, _ = fmt.Fprintf(w, "  %-40s observed=%-6s rps  suggested=%-6.2f rps (burst=%d)\n",
				s.Route, formatObservedRPS(s.ObservedRPS), s.SuggestedRPS, s.SuggestedBurst)
		}
	}
	if !r.DryRun {
		return
	}
	// Dry-run preview section (ADR-104 amendment 5, issue #881
	// Phase 4 D2). The candidate echo + per-consumer limitation
	// note appear FIRST so a customer reading the dry-run output
	// knows what the preview is and isn't before scanning the
	// per-route counts.
	_, _ = fmt.Fprintf(w, "\nDry-run preview (candidate rps=%.2f burst=%d):\n", r.CandidateRPS, r.CandidateBurst)
	if r.PerConsumerLimitNote != "" {
		_, _ = fmt.Fprintf(w, "  Note: %s\n", r.PerConsumerLimitNote)
	}
	if len(r.WouldHaveRejected) == 0 {
		_, _ = fmt.Fprintln(w, "  Minutes over the candidate rate: (no per-route counts — degraded source or empty window)")
		return
	}
	// over_cap_count counts 1-minute windows whose average rate exceeded
	// the candidate; burst is not modelled, so a bursty route can be
	// throttled in minutes whose average stays under it.
	_, _ = fmt.Fprintln(w, "  Minutes over the candidate rate (1-minute averages; burst not modelled):")
	for _, p := range r.WouldHaveRejected {
		_, _ = fmt.Fprintf(w, "    %-40s %.0f min\n", p.Route, p.OverCapCount)
	}
}
