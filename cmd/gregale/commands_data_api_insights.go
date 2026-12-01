// adr: 20261130200000 — query insights: shapes ranked by database time, index advice, slow-query alert.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dataapiinsights"
)

const (
	dataAPIInsightsUsage = "usage: gregale data-api insights NAME [--since DURATION|RFC3339] [--sort time|p95|requests] [--limit N] [--min-ms MS] [--compare-deploy]\n" +
		"       gregale data-api insights NAME --write-migration SHAPE [--migrations DIR] [--since DURATION]\n" +
		"       gregale data-api insights NAME --alert-over DURATION --alert-channel ID[,...] [--alert-count N] [--alert-window 5m|15m|1h|6h|24h] [--no-restart]\n" +
		"       gregale data-api insights NAME --alert-off [--no-restart]"
	// dataAPISlowQueryKey is the runtime setting that logs a
	// data_api_slow_query line for each request at or over it.
	dataAPISlowQueryKey = "DATA_API_SLOW_QUERY_MS"
	// dataAPISlowQueryAlert names the one slow-query rule per Data API.
	dataAPISlowQueryAlert = "data-api-slow-queries"
	// dataAPISlowQueryLogQuery matches the runtime's slow-query lines.
	dataAPISlowQueryLogQuery = "q=data_api_slow_query"
)

type dataAPIInsightsFlags struct {
	since, sort, writeMigration, migrations, alertOver, alertChannels, alertWindow string
	limit, alertCount                                                              int
	minMS                                                                          float64
	compare, alertOff, noRestart                                                   bool
}

func (f dataAPIInsightsFlags) alerting() bool { return f.alertOver != "" || f.alertOff }

func parseDataAPIInsightsFlags(args []string) (string, dataAPIInsightsFlags, bool) {
	var f dataAPIInsightsFlags
	fs := newFlagSet("data-api insights", flag.ContinueOnError)
	fs.StringVar(&f.since, "since", "24h", "lookback such as 1h or 24h, or an RFC3339 time") // api.DataAPIInsightsDefaultLookback
	fs.StringVar(&f.sort, "sort", dataapiinsights.SortTime, "time (total database time), p95 or requests")
	fs.IntVar(&f.limit, "limit", api.DataAPIInsightsDefaultShapes, fmt.Sprintf("shapes to show, 1 to %d", api.DataAPIInsightsMaxShapes))
	fs.Float64Var(&f.minMS, "min-ms", api.DataAPIInsightsDefaultMinMS, "p95 in milliseconds below which a shape gets no index advice")
	fs.BoolVar(&f.compare, "compare-deploy", false, "compare each shape with the deployment before the live one")
	fs.StringVar(&f.writeMigration, "write-migration", "", "write the advised index for the shape with this id prefix as a migration")
	fs.StringVar(&f.migrations, "migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	fs.StringVar(&f.alertOver, "alert-over", "", "alert when requests take at least this long, such as 500ms")
	fs.StringVar(&f.alertChannels, "alert-channel", "", "notification channels (id or name, comma-separated) the alert notifies")
	fs.IntVar(&f.alertCount, "alert-count", 5, "slow requests in the window that fire the alert")
	fs.StringVar(&f.alertWindow, "alert-window", "15m", "alert window: 5m, 15m, 1h, 6h or 24h")
	fs.BoolVar(&f.alertOff, "alert-off", false, "remove the slow-query alert and stop logging slow queries")
	fs.BoolVar(&f.noRestart, "no-restart", false, "store the slow-query setting without a fresh restart")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) {
		return "", f, false
	}
	ok := f.limit >= 1 && f.limit <= api.DataAPIInsightsMaxShapes && f.minMS >= 0 && dataAPIDiagnosticAllowed(f.sort, dataapiinsights.SortTime, dataapiinsights.SortP95, dataapiinsights.SortRequests) &&
		(f.alertOver == "" || !f.alertOff) && (!f.alerting() || (f.writeMigration == "" && !f.compare)) && (f.alertOver == "" || f.alertChannels != "") &&
		f.alertCount >= 1 && f.alertCount <= 100000 && dataAPIDiagnosticAllowed(f.alertWindow, api.LogSearchAlertWindowSpecs...)
	return fs.Arg(0), f, ok
}

func cmdDataAPIInsights(args []string) int {
	slug, f, ok := parseDataAPIInsightsFlags(args)
	if !ok {
		PrintUsage(os.Stderr, dataAPIInsightsUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if f.alerting() {
		receipt, err := setDataAPISlowQueryAlert(ctx, client, slug, f)
		if err != nil {
			return printErr("Could not configure the slow-query alert", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(receipt))
		}
		_, _ = fmt.Fprint(osStdout, dataAPISlowQueryAlertText(receipt))
		return 0
	}
	report, err := dataAPIInsights(ctx, client, slug, f)
	if err != nil {
		return printErr("Could not read query insights", err)
	}
	if f.writeMigration != "" {
		return writeDataAPIInsightsMigration(slug, report, f)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIInsightsText(report))
	return 0
}

// dataAPIInsightsReport is the CLI's report: the shared one plus the app.
type dataAPIInsightsReport struct {
	App string `json:"app"`
	dataapiinsights.Report
}

func dataAPIInsights(ctx context.Context, client *api.Client, slug string, f dataAPIInsightsFlags) (dataAPIInsightsReport, error) {
	since, err := normalizeLogsSince(f.since, logsSourceRuntime, time.Now())
	if err != nil {
		return dataAPIInsightsReport{}, err
	}
	opts := dataapiinsights.Options{Since: since, Sort: f.sort, Limit: f.limit, MinMS: f.minMS}
	if f.writeMigration != "" {
		opts.Limit, opts.MinMS = 0, 0
	}
	if f.compare {
		page, err := client.ListAppDeployments(ctx, slug, "", 20)
		if err != nil {
			return dataAPIInsightsReport{}, fmt.Errorf("list deployments: %w", err)
		}
		if opts.Deployment, opts.Previous = dataapiinsights.Deployments(page.Items); opts.Previous == "" {
			return dataAPIInsightsReport{}, errors.New("no earlier deployment to compare with")
		}
	}
	report, err := dataapiinsights.Build(ctx, dataapiinsights.Sources{
		Logs: func(ctx context.Context, deployment string) (io.ReadCloser, error) {
			return client.StreamAppLogs(ctx, slug, deployment, false, api.LogFilter{Since: since})
		},
		Indexes: func(ctx context.Context) (api.DataAPIMCPResponse, error) {
			return client.DataAPIMCP(ctx, slug, api.DataAPIMCPRequest{Operation: api.DataAPIMCPIndexes})
		},
	}, opts)
	return dataAPIInsightsReport{App: slug, Report: report}, err
}

func writeDataAPIInsightsMigration(slug string, report dataAPIInsightsReport, f dataAPIInsightsFlags) int {
	var match []dataapiinsights.ShapeStats
	for _, s := range report.Shapes {
		if strings.HasPrefix(s.ShapeID, strings.ToLower(f.writeMigration)) {
			match = append(match, s)
		}
	}
	switch {
	case len(match) != 1:
		return printErr("No single shape", fmt.Errorf("%d shapes since %s start with %q; copy the id from `gregale data-api insights %s`", len(match), report.Since, f.writeMigration, slug))
	case report.Indexes != dataapiinsights.IndexesLive:
		return printErr("No index advice", errors.New(dataAPIInsightsIndexesHint(slug, report.Indexes)))
	case !match[0].Advice.Missing():
		return printErr("No index to add", errors.New(dataAPIInsightsAdviceLine(match[0].Advice)))
	}
	advice := *match[0].Advice
	command := fmt.Sprintf("gregale data-api insights %s --write-migration %s", slug, f.writeMigration)
	path, err := writeDataAPIMigration(f.migrations, "index_"+strings.ReplaceAll(advice.Table, ".", "_"), dataapiinsights.Migration(advice, command))
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": slug, "path": path, "advice": advice}))
	}
	PrintOK(osStdout, "Wrote %s", path)
	if advice.Warning != "" {
		_, _ = fmt.Fprintln(osStdout, "Warning: "+advice.Warning+".")
	}
	_, _ = fmt.Fprintf(osStdout, "Apply it with `gregale data-api deploy %s`.\n", slug)
	return 0
}

func dataAPIInsightsText(r dataAPIInsightsReport) string {
	var b strings.Builder
	sorts := map[string]string{dataapiinsights.SortTime: "total database time", dataapiinsights.SortP95: "p95", dataapiinsights.SortRequests: "requests"}
	fmt.Fprintf(&b, "Query shapes for %s since %s, by %s\n", r.App, r.Since, sorts[r.Sort])
	if r.ShapedRequests == 0 {
		if r.UnshapedRequests > 0 {
			fmt.Fprintf(&b, "%d requests carry no query shape. Turn shapes on with `gregale data-api configure %s --query-shapes on`.\n", r.UnshapedRequests, r.App)
		} else {
			b.WriteString("No data requests in the window.\n")
		}
		return b.String()
	}
	fmt.Fprintf(&b, "%d requests in %d shapes; %d missing indexes.\n", r.ShapedRequests, r.TotalShapes, r.MissingIndexes)
	if r.Previous != "" {
		fmt.Fprintf(&b, "Compared with deployment %s (live: %s).\n", r.Previous, r.Deployment)
	}
	for i, s := range r.Shapes {
		fmt.Fprintf(&b, "\n%2d. %s  %s %s  %s\n", i+1, s.ShapeID[:12], s.Method, s.Operation, dataAPIShapeSummary(s.Shape))
		fmt.Fprintf(&b, "    %d requests, %d errors, p95 %s, database %s total\n", s.Requests, s.Errors, dataAPIInsightsP95(s), dataAPIInsightsMS(s.TotalMS))
		if s.ChangePercent != nil {
			fmt.Fprintf(&b, "    %+.1f%% p95 since the last deploy\n", *s.ChangePercent)
		} else if r.Previous != "" && s.Previous == nil {
			b.WriteString("    new since the last deploy\n")
		}
		if line := dataAPIInsightsAdviceLine(s.Advice); line != "" {
			fmt.Fprintf(&b, "    %s\n", line)
		}
		if s.Advice.Missing() {
			fmt.Fprintf(&b, "    Write it: gregale data-api insights %s --write-migration %s\n", r.App, s.ShapeID[:12])
		}
	}
	if hint := dataAPIInsightsIndexesHint(r.App, r.Indexes); hint != "" && r.Indexes != dataapiinsights.IndexesLive {
		fmt.Fprintf(&b, "\nNo index advice: %s\n", hint)
	}
	if r.UnshapedRequests > 0 {
		fmt.Fprintf(&b, "\n%d requests carry no query shape; `gregale data-api configure %s --query-shapes on` adds them.\n", r.UnshapedRequests, r.App)
	}
	if r.Partial != "" {
		fmt.Fprintf(&b, "\nPartial: %s.\n", r.Partial)
	}
	return b.String()
}

func dataAPIShapeSummary(s dataapiinsights.Shape) string {
	var parts []string
	for _, f := range s.Filters {
		parts = append(parts, f.Column+" "+f.Operator)
	}
	if len(s.Order) > 0 {
		var order []string
		for _, o := range s.Order {
			column := o.Column
			if !o.Ascending {
				column += " desc"
			}
			order = append(order, column)
		}
		parts = append(parts, "order by "+strings.Join(order, ", "))
	}
	if s.Limit {
		parts = append(parts, "limit")
	}
	if s.Offset {
		parts = append(parts, "offset")
	}
	if s.Count != "" && s.Count != "none" {
		parts = append(parts, "count "+s.Count)
	}
	if len(parts) == 0 {
		return "(no filters)"
	}
	return strings.Join(parts, ", ")
}

func dataAPIInsightsP95(s dataapiinsights.ShapeStats) string {
	switch {
	case s.DatabaseMS.P95 != nil:
		return dataAPIInsightsMS(*s.DatabaseMS.P95) + " in the database (" + dataAPIInsightsMS(*s.LatencyMS.P95) + " overall)"
	case s.LatencyMS.P95 != nil:
		return dataAPIInsightsMS(*s.LatencyMS.P95) + " overall"
	}
	return "unknown"
}

func dataAPIInsightsMS(ms float64) string {
	if ms >= 1000 {
		return strconv.FormatFloat(ms/1000, 'f', 1, 64) + " s"
	}
	return strconv.FormatFloat(ms, 'f', -1, 64) + " ms"
}

func dataAPIInsightsAdviceLine(a *dataapiinsights.Advice) string {
	switch {
	case a == nil:
		return ""
	case a.SQL != "":
		line := "Missing index: " + a.SQL
		if a.Warning != "" {
			line += "\n    Warning: " + a.Warning + "."
		}
		return line
	case a.CoveredBy != "":
		return "Served by index " + a.CoveredBy + "."
	}
	return "No index: " + a.Note + "."
}

func dataAPIInsightsIndexesHint(slug, state string) string {
	switch state {
	case dataapiinsights.IndexesMCPOff:
		return fmt.Sprintf("the live indexes are read through the API's MCP data tools; turn them on with `gregale data-api configure %s --mcp on --mcp-read-only`", slug)
	case dataapiinsights.IndexesOldRuntime:
		return fmt.Sprintf("the runtime predates index reads; update it with `gregale data-api deploy %s`", slug)
	case dataapiinsights.IndexesUnavailable:
		return "the runtime could not list its indexes; try again"
	}
	return ""
}

type dataAPISlowQueryAlertReceipt struct {
	App         string   `json:"app"`
	Enabled     bool     `json:"enabled"`
	ThresholdMS int      `json:"threshold_ms,omitempty"`
	Count       int      `json:"count,omitempty"`
	Window      string   `json:"window,omitempty"`
	RuleID      string   `json:"rule_id,omitempty"`
	Channels    []string `json:"channel_ids,omitempty"`
	Restarted   bool     `json:"restarted"`
	Parked      bool     `json:"parked,omitempty"`
}

// setDataAPISlowQueryAlert stores the runtime's slow-query threshold and
// replaces the app's one slow-query log alert, or removes both.
func setDataAPISlowQueryAlert(ctx context.Context, client *api.Client, slug string, f dataAPIInsightsFlags) (dataAPISlowQueryAlertReceipt, error) {
	receipt := dataAPISlowQueryAlertReceipt{App: slug, Enabled: !f.alertOff}
	var channels []string
	if !f.alertOff {
		over, err := time.ParseDuration(f.alertOver)
		if err != nil || over < 10*time.Millisecond || over > time.Minute || over%time.Millisecond != 0 {
			return receipt, errors.New("--alert-over must be whole milliseconds from 10ms to 1m, such as 500ms")
		}
		receipt.ThresholdMS, receipt.Count, receipt.Window = int(over/time.Millisecond), f.alertCount, f.alertWindow
		if channels, err = dataAPIAlertChannels(ctx, client, strings.Split(f.alertChannels, ",")); err != nil {
			return receipt, err
		}
	}
	rules, err := client.ListAlertRules(ctx, slug)
	if err != nil {
		return receipt, fmt.Errorf("list alert rules: %w", err)
	}
	for _, rule := range rules {
		if rule.Name == dataAPISlowQueryAlert {
			if err := client.DeleteAlertRule(ctx, slug, rule.ID); err != nil {
				return receipt, fmt.Errorf("replace the slow-query alert: %w", err)
			}
		}
	}
	if f.alertOff {
		err = unsetDataAPISetting(ctx, client, slug, dataAPISlowQueryKey, api.DefaultEnvScope)
	} else if err = client.SetSecretWithScope(ctx, slug, dataAPISlowQueryKey, strconv.Itoa(receipt.ThresholdMS), api.DefaultEnvScope); err == nil {
		var rule api.AlertRuleResponse
		rule, err = client.CreateAlertRule(ctx, slug, api.CreateAlertRuleRequest{Name: dataAPISlowQueryAlert, Metric: api.AlertRuleMetricLogSearchMatches,
			LogQuery: dataAPISlowQueryLogQuery, Comparison: "gte", Threshold: float64(f.alertCount), WindowSpec: f.alertWindow, ChannelIDs: channels})
		receipt.RuleID, receipt.Channels = rule.ID, channels
	}
	if err != nil || f.noRestart {
		return receipt, err
	}
	_, receipt.Parked, err = restartDataAPISettings(ctx, client, slug)
	receipt.Restarted = err == nil && !receipt.Parked
	return receipt, err
}

func dataAPISlowQueryAlertText(r dataAPISlowQueryAlertReceipt) string {
	var b strings.Builder
	if r.Enabled {
		fmt.Fprintf(&b, "Slow-query alert on for %s: %d or more requests of at least %d ms in %s notify %d channel(s).\n", r.App, r.Count, r.ThresholdMS, r.Window, len(r.Channels))
	} else {
		fmt.Fprintf(&b, "Slow-query alert off for %s.\n", r.App)
	}
	switch {
	case r.Restarted:
		b.WriteString("The Data API restarted with the new setting.\n")
	case r.Parked:
		b.WriteString("The Data API is parked; it reads the setting on its next wake.\n")
	default:
		fmt.Fprintf(&b, "Apply the setting with `gregale data-api refresh %s`.\n", r.App)
	}
	return b.String()
}
