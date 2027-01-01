package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const analyticsCmdUsage = "usage: gregale metric requests [<slug>] [--since 24h] [--until RFC3339] [--by route|country|referrer_host|ua_family|status|status_class|consumer_id] [--status 404|4xx|5xx] [--country US] [--consumer ID] [--compare] [--series]"
const analyticsCmdDocsTopic = "analytics"
const analyticsClampNote = "Note: requested window was clamped to plan telemetry retention."

var analyticsGroupBys = map[string]struct{}{
	"route": {}, "country": {}, "referrer_host": {}, "ua_family": {}, "status": {}, "status_class": {}, "consumer_id": {},
}

// analyticsValueFlags are the command's flags that take a value, so the
// argument after one is never mistaken for the slug.
var analyticsValueFlags = map[string]struct{}{
	"since": {}, "until": {}, "by": {}, "app": {}, "range": {}, "status": {}, "country": {}, "consumer": {},
}

func cmdAnalytics(args []string) int {
	fs := newFlagSet("analytics", flag.ContinueOnError)
	since := fs.String("since", "24h", "lookback window (for example 24h or 7d)")
	until := fs.String("until", "", "exclusive RFC3339 end timestamp")
	by := fs.String("by", "route", "grouping dimension")
	status := fs.String("status", "", "only requests answered with this status code or class (404, 4xx, 5xx)")
	country := fs.String("country", "", "only requests from this two-letter country code")
	consumer := fs.String("consumer", "", "only requests of this API consumer's UUID")
	compare := fs.Bool("compare", false, "compare with the previous window of the same length")
	series := fs.Bool("series", false, "show requests, errors and latency over time instead of groups")
	app := fs.String("app", "", appSlugFlagUsage)
	// `gregale metric requests` runs this command, and the metric noun's
	// help names --range for every view: accept it as the lookback window.
	window := fs.String("range", "", "lookback window; same as --since")
	if err := fs.Parse(normalizeAnalyticsArgs(args)); err != nil {
		return 1
	}
	if *window != "" {
		*since = *window
	}
	pos, err := mergeAppFlag(fs.Args(), *app, 1)
	if err != nil || len(pos) > 1 {
		PrintUsage(os.Stderr, analyticsCmdUsage, analyticsCmdDocsTopic)
		return 1
	}
	slug := ""
	if len(pos) == 1 {
		slug = pos[0]
	} else {
		var resolveErr error
		slug, resolveErr = resolveRequiredAppSlug("")
		if resolveErr != nil {
			if errors.Is(resolveErr, errProjectContextNotFound) {
				PrintUsage(os.Stderr, analyticsCmdUsage+"\nOr run `gregale link <project-slug>` in this checkout.", analyticsCmdDocsTopic)
				return 1
			}
			return printErr("Could not read local project context", resolveErr)
		}
	}
	if _, ok := analyticsGroupBys[*by]; !ok {
		PrintUsage(os.Stderr, analyticsCmdUsage+"\nerror: --by must be one of route, country, referrer_host, ua_family, status, status_class, consumer_id", analyticsCmdDocsTopic)
		return 1
	}
	byGiven := false
	fs.Visit(func(f *flag.Flag) { byGiven = byGiven || f.Name == "by" })
	if *series && (*compare || byGiven) {
		PrintUsage(os.Stderr, analyticsCmdUsage+"\nerror: --series shows the app over time; it cannot be combined with --by or --compare", analyticsCmdDocsTopic)
		return 1
	}
	if *country != "" || *consumer != "" {
		if byGiven || *status != "" || *country != "" && *consumer != "" {
			PrintUsage(os.Stderr, analyticsCmdUsage+"\nerror: --country and --consumer cannot be combined with each other, --by or --status", analyticsCmdDocsTopic)
			return 1
		}
		*by = ""
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *series {
		return showRequestAnalyticsSeries(client, slug, api.AppRequestAnalyticsTimeseriesOptions{Since: *since, Until: *until, Status: *status, Country: *country, ConsumerID: *consumer, Bucket: "5m"})
	}
	opts := api.AppRequestAnalyticsOptions{Since: *since, Until: *until, GroupBy: *by, Status: *status, Country: *country, ConsumerID: *consumer}
	if *compare {
		opts.Compare = "previous"
	}
	response, err := client.GetAppRequestAnalyticsOpts(context.Background(), slug, opts)
	if err != nil {
		return printErr("Could not fetch analytics", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(response))
	}
	renderRequestAnalytics(osStdout, response)
	return 0
}

// normalizeAnalyticsArgs permits the documented slug-first form while keeping
// the traditional flags-first spelling. flag.FlagSet stops parsing at the
// first positional, so move the one slug behind the known value flags. A
// value flag keeps its value with it in either spelling (-x or --x);
// without --app here, `--app shop --since 7d` became app="--since".
func normalizeAnalyticsArgs(args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, 1)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name := strings.TrimLeft(arg, "-")
		if strings.HasPrefix(arg, "-") && strings.Contains(name, "=") {
			flags = append(flags, arg)
			continue
		}
		if _, value := analyticsValueFlags[name]; value && strings.HasPrefix(arg, "-") {
			flags = append(flags, arg)
			if i+1 >= len(args) {
				// Preserve flag.FlagSet's native "needs an argument" error
				// without letting an earlier slug become the missing value.
				return flags
			}
			i++
			flags = append(flags, args[i])
			continue
		}
		if strings.HasPrefix(arg, "-") {
			flags = append(flags, arg)
			continue
		}
		positionals = append(positionals, arg)
	}
	return append(flags, positionals...)
}

// analyticsChange is now against before as a signed percentage, or "new"
// when before had none.
func analyticsChange(now, before int64) string {
	if before == 0 {
		if now == 0 {
			return "no change"
		}
		return "new"
	}
	return fmt.Sprintf("%+.1f%%", float64(now-before)*100/float64(before))
}

// renderAnalyticsTelemetry prints whether the window's requests were all
// recorded, with the reasons when they may not have been.
func renderAnalyticsTelemetry(w io.Writer, complete *bool, gaps []string) {
	if complete == nil {
		_, _ = fmt.Fprintln(w, "Telemetry:  completeness unknown")
	} else if !*complete {
		_, _ = fmt.Fprintln(w, "Telemetry:  incomplete; totals may be missing requests")
	}
	for _, gap := range gaps {
		_, _ = fmt.Fprintf(w, "  - %s\n", gap)
	}
}

// renderAnalyticsValueFilter names the country or consumer a filtered answer
// covers, and how many requests the platform kept without theirs.
func renderAnalyticsValueFilter(w io.Writer, country, consumerID string, unlisted int64) {
	switch {
	case country != "":
		_, _ = fmt.Fprintf(w, "Country:    %s only\n", country)
	case consumerID != "":
		_, _ = fmt.Fprintf(w, "Consumer:   %s only\n", consumerID)
	default:
		return
	}
	renderAnalyticsUnlisted(w, "this window", consumerID, unlisted)
}

// renderAnalyticsUnlisted says by how much a filtered window can be short.
func renderAnalyticsUnlisted(w io.Writer, window, consumerID string, unlisted int64) {
	if unlisted == 0 {
		return
	}
	what := "country"
	if consumerID != "" {
		what = "consumer"
	}
	_, _ = fmt.Fprintf(w, "  - %d requests in %s have no %s listed, so its totals may be up to that many short\n", unlisted, window, what)
}

func renderRequestAnalytics(w io.Writer, response api.RequestAnalyticsResponse) {
	_, _ = fmt.Fprintf(w, "App:        %s\n", response.Slug)
	_, _ = fmt.Fprintf(w, "Group by:   %s\n", response.GroupBy)
	_, _ = fmt.Fprintf(w, "Window:     %s (%s to %s)\n", response.Since, analyticsWindowTime(response.From), analyticsWindowTime(response.Until))
	renderAnalyticsTelemetry(w, response.TelemetryComplete, response.TelemetryGaps)
	renderAnalyticsValueFilter(w, response.Country, response.ConsumerID, response.UnlistedRequests)
	omitted := response.Omitted
	if response.Status != "" {
		_, _ = fmt.Fprintf(w, "Status:     %s only\n", response.Status)
	}
	if response.Status != "" || response.Country != "" || response.ConsumerID != "" {
		// A filtered answer leaves the per-route detail out by design, so only
		// the comparison the caller asked for is listed as unavailable.
		omitted = nil
		if slices.Contains(response.Omitted, "previous_period") {
			omitted = []string{"previous_period"}
		}
	}
	if len(omitted) > 0 {
		_, _ = fmt.Fprintf(w, "Unavailable: %s\n", strings.ReplaceAll(strings.Join(omitted, ", "), "_", " "))
	}
	// Recorded request log, so it can trail the gateway counters that
	// `gregale metric <app>` reads (Hunt 32 H32-27).
	_, _ = fmt.Fprintf(w, "Requests:   %d (recorded request log)\n", response.Requests)
	// Request analytics count every HTTP status >= 400 (MCP error_basis
	// http_status_gte_400); alerts, SLOs and app health count only 5xx, so
	// the label says which one this is (ADR-20261110090000).
	_, _ = fmt.Fprintf(w, "Errors:     %d (%.2f%%, 4xx+5xx)\n", response.ErrorRequests, response.ErrorRatePct)
	// cold_boots counts requests served by a cold start, not boots: every
	// request held during one wake counts (2026-11-24 telemetry audit).
	_, _ = fmt.Fprintf(w, "Cold starts: %d requests served by a cold start\n", response.ColdBoots)
	_, _ = fmt.Fprintf(w, "Latency:    p50=%dms p95=%dms p99=%dms\n", response.P50MS, response.P95MS, response.P99MS)
	if p := response.Previous; p != nil {
		_, _ = fmt.Fprintf(w, "Previous:   %d requests (%s), errors %.2f%%, p95=%dms (%s to %s)\n",
			p.Requests, analyticsChange(response.Requests, p.Requests), p.ErrorRatePct, p.P95MS,
			analyticsWindowTime(p.From), analyticsWindowTime(p.Until))
		renderAnalyticsUnlisted(w, "the previous window", response.ConsumerID, p.UnlistedRequests)
	}
	if len(response.Groups) == 0 {
		_, _ = fmt.Fprintln(w, "Groups:     (none)")
		// An empty clamped window most often means the requested range is
		// older than the plan keeps, so the note matters most here.
		renderRequestAnalyticsClampNote(w, response)
		return
	}
	// Only route groups carry a method; by status, country or referrer the
	// column printed empty on every row (prod hunt r46).
	withMethod := slices.ContainsFunc(response.Groups, func(g api.RequestAnalyticsGroup) bool { return g.Method != "" })
	if withMethod {
		_, _ = fmt.Fprintln(w, "\nValue\tMethod\tRequests\tErrors (4xx+5xx)\tp50\tp95\tp99")
	} else {
		_, _ = fmt.Fprintln(w, "\nValue\tRequests\tErrors (4xx+5xx)\tp50\tp95\tp99")
	}
	for _, group := range response.Groups {
		value := group.Value
		if withMethod {
			value += "\t" + group.Method
		}
		change := ""
		if response.Previous != nil {
			change = "\tvs previous: unknown"
			if p := group.Previous; p != nil {
				change = fmt.Sprintf("\tvs previous: %s requests, errors %.2f%%, p95 %dms", analyticsChange(group.Requests, p.Requests), p.ErrorRatePct, p.P95MS)
			}
		}
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d (%.2f%%)\t%dms\t%dms\t%dms%s\n",
			value, group.Requests, group.ErrorRequests,
			group.ErrorRatePct, group.P50MS, group.P95MS, group.P99MS, change)
	}
	if response.GroupsTruncated {
		_, _ = fmt.Fprintf(w, "\nShowing the top %d groups plus __other__.\n", response.GroupsLimit)
	}
	renderRequestAnalyticsClampNote(w, response)
}

func renderRequestAnalyticsClampNote(w io.Writer, response api.RequestAnalyticsResponse) {
	if response.WindowClamped {
		_, _ = fmt.Fprintln(w, analyticsClampNote)
	}
}

// analyticsWindowTime prints a window bound to the second in UTC; the API
// sends RFC 3339 with nanoseconds, which read as noise in a header (Hunt 12
// H12-23). An unparseable value prints as sent.
func analyticsWindowTime(v string) string {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return v
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}
