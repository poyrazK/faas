// commands_alerts.go — `gregale alerts <list|add|info|update|rm|rotate-secret>`
// (Tier C). Mirrors commands_webhooks.go exactly: same dispatcher shape,
// same flag conventions, same rotate-secret contract (server-minted
// plaintext dropped — alerts.go:227-233).
//
// Auth: every route goes through authLimited → requireMFA →
// requireScope(ScopesReadSurface|ScopesDeployWriteSurface). Free /
// Hobby customers without MFA enrolled will hit 403 on every leaf;
// surface the server's APIError verbatim (consistent with the
// Tier B admin consume-credits 403 hint pattern, commands_admin.go:140-150).
//
// Closed-set drift test (commands_webhooks.go:127-134 mirrored): all
// five enum-typed flags --metric / --comparison / --window-spec /
// --failure-source / --action are validated against the pkg/api.AllowedAlertRule*
// slices BEFORE the network round-trip. A CLI typo costs zero latency.

package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// flagName constants — lifted from string literals so goconst stops
// flagging the repetition when the same flag name appears in both
// the fs.Bool definition and the fs.Visit matcher (pointer-shape
// detection in cmdAlertUpdate).
const (
	flagNameEnabled         = "enabled"
	flagNameCooldownMinutes = "cooldown-minutes"
	flagNameAction          = "action"
	flagNameNotifyResolved  = "notify-resolved"
)

func cmdAlerts(args []string) int {
	parent, _ := lookupCliCommand("alerts")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale alerts <list|add|info|deliveries|update|rm|rotate-secret|preset|actions> --app <slug>", "alerts")
		return 1
	}
	switch args[0] {
	case "actions":
		return cmdAlertActions(args[1:])
	case subList:
		return cmdAlertList(args[1:])
	case subAdd:
		return cmdAlertAdd(args[1:])
	case subInfo:
		return cmdAlertInfo(args[1:])
	case "deliveries":
		return cmdAlertDeliveries(args[1:])
	case subUpdate:
		return cmdAlertUpdate(args[1:])
	case subRm:
		return cmdAlertRm(args[1:])
	case "rotate-secret":
		return cmdAlertRotateSecret(args[1:])
	case "preset":
		// Issue #1233 / ADR-123 — alert-preset catalog +
		// instantiate-from-preset. Two leaves under preset:
		// list, enable. Documented at commands_alert_presets.go.
		return cmdAlertsPreset(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown alerts subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "alerts", parent, args[0])
}

// cmdAlertList mirrors cmdWebhookList. The SDK returns a flat slice;
// human-mode renders name | metric | threshold | window | state.
func cmdAlertList(args []string) int {
	fs := newFlagSet("alerts list", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	environment := fs.String("environment", "", "project environment whose rules to list (default production)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" {
		PrintUsage(os.Stderr, "usage: gregale alert list [--app <slug>]", "alerts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	rules, err := client.ListAlertRulesInEnvironment(context.Background(), *slug, *environment)
	if err != nil {
		return printErr("List failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(rules))
	}
	if len(rules) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no alert rules)")
		return 0
	}
	for _, r := range rules {
		fmt.Printf("%-32s %-22s %-18s %-6s %-6s %s\n", r.ID, r.Metric, r.WindowSpec, formatThreshold(r.Threshold), r.Comparison, alertRuleDisplayName(r))
	}
	return 0
}

// cmdAlertAdd mirrors cmdWebhookAdd. Validates closed-set fields
// locally, then sends the request. failure-source is required iff
// metric == failed_invocations (constraint: alert_rules_failure_source_xor_chk).
func cmdAlertAdd(args []string) int {
	fs := newFlagSet("alerts add", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	environment := fs.String("environment", "", "project environment the rule watches (default production); a stage's rule watches its own requests, errors, latency, cold starts or failed invocations")
	name := fs.String("name", "", "rule name (required, 3..120 chars)")
	eventSubscription := fs.String("event-subscription-id", "", "subscription UUID for event consumer health alerts")
	readinessScope := fs.String("mcp-readiness-scope", "", "readiness environment; omitted means all environments (immutable)")
	edgeRule := fs.String("edge-rule-id", "", "edge rule id for edge_rule_hits / edge_rule_log_hits (empty = every rule of the app; ADR-1192)")
	metric := fs.String("metric", "", "metric (closed set; includes MCP task, event retention, and event storage metrics)")
	comparison := fs.String("comparison", "", "comparison (gt|gte|lt|lte)")
	threshold := fs.Float64("threshold", math.NaN(), "threshold value (must be finite)")
	windowSpec := fs.String("window-spec", "", "window (5m|15m|1h|6h|24h|7d|15d)")
	failureSource := fs.String("failure-source", "", "failure source (any|cron|queue|delayed_task|async_invoke|inbound_webhook) — required iff --metric=failed_invocations")
	customMetric := fs.String("custom-metric", "", "pushed custom metric name — required iff --metric=custom_metric")
	jobName := fs.String("job", "", "with --metric job_failures: count only this job's failed runs")
	cronID := fs.String("cron", "", "with --metric cron_missed_runs, or failed_invocations --failure-source cron: watch only this cron (cron id)")
	agentName := fs.String("agent", "", "with an agent_* --metric: watch only this agent")
	scoreName := fs.String("score", "", "with --metric agent_run_score_avg or agent_trace_score_avg: average only this score")
	var metricLabels multiFlag
	fs.Var(&metricLabels, "metric-label", "with --custom-metric: watch the series with this label, key=value (repeatable)")
	sloID := fs.String("slo", "", "SLO id or name — required iff --metric is slo_budget_burn or slo_budget_remaining_pct")
	syntheticCheck := fs.String("synthetic-check", "", "synthetic check id or name — required iff --metric is synthetic_check_*")
	logQuery := fs.String("log-query", "", "log search filters, e.g. 'level=error&q=timeout' — with --metric log_search_matches")
	savedSearch := fs.String("saved-search", "", "copy a saved log search's filters — with --metric log_search_matches")
	action := fs.String(flagNameAction, "", "action (webhook|rollback|demote|promote; defaults to webhook)")
	webhookURL := fs.String("webhook-url", "", "webhook URL (http(s)://...; https recommended); optional with --channel")
	var channels stringListFlag
	fs.Var(&channels, "channel", "notification channel id to deliver to (repeatable, up to 5)")
	webhookSecret := fs.String("webhook-secret", "", "webhook secret (compatibility; visible in argv; prefer --webhook-secret-stdin)")
	webhookSecretStdin := fs.Bool("webhook-secret-stdin", false, "read the webhook secret from stdin")
	postWindow := fs.Duration("post-deploy-rollback-window", 0, "completed-release recovery window (0 off; up to 1h; requires rollback action)")
	cooldown := fs.Int(flagNameCooldownMinutes, api.AlertRuleDefaultCooldownMinutes, fmt.Sprintf("cooldown window in minutes (%d..%d)", api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes))
	enabled := fs.Bool(flagNameEnabled, true, "whether the rule is enabled")
	notifyResolved := fs.Bool(flagNameNotifyResolved, false, "also send the webhook a signed alert.resolved event when the rule recovers")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if err := resolveAlertSecret(webhookSecret, *webhookSecretStdin); err != nil {
		return printErr("Invalid webhook secret input", err)
	}
	warnShortAlertSecret(*webhookSecret)

	if code, ok := requireAlertCreateFlags(slug, name, metric, comparison, windowSpec, webhookURL, webhookSecret, threshold, cooldown, len(channels) > 0); !ok {
		return code
	}
	if !validateAlertClosedSets(metric, comparison, windowSpec, failureSource, action) {
		return 1
	}
	if (*metric == api.AlertRuleMetricCustomMetric) != (*customMetric != "") {
		return printErr("Invalid custom-metric", fmt.Errorf("--custom-metric is required with --metric=custom_metric and not allowed otherwise"))
	}
	labels, err := metricLabelFlags(metricLabels)
	if err != nil {
		return printErr("Invalid metric label", err)
	}
	if len(labels) > 0 && *customMetric == "" {
		return printErr("Invalid metric label", fmt.Errorf("--metric-label applies to --custom-metric"))
	}
	if api.IsSLOAlertMetric(*metric) != (*sloID != "") {
		return printErr("Invalid slo", fmt.Errorf("--slo is required with --metric slo_budget_burn or slo_budget_remaining_pct and not allowed otherwise"))
	}
	if api.IsSyntheticCheckAlertMetric(*metric) != (*syntheticCheck != "") {
		return printErr("Invalid synthetic-check", fmt.Errorf("--synthetic-check is required with --metric synthetic_check_* and not allowed otherwise"))
	}
	if (*metric == api.AlertRuleMetricLogSearchMatches) != (*logQuery != "" || *savedSearch != "") || *logQuery != "" && *savedSearch != "" {
		return printErr("Invalid log search", fmt.Errorf("--metric log_search_matches takes exactly one of --log-query or --saved-search; other metrics take neither"))
	}
	windowSeconds, err := alertRollbackWindowSeconds(*postWindow)
	if err != nil || windowSeconds > 0 && *action != "rollback" {
		return printErr("Invalid post-deploy rollback window", fmt.Errorf("requires action=rollback and a whole-second duration from 0 to 1h"))
	}
	if !api.IsFiniteFloat(*threshold) {
		return printErr("Invalid threshold", fmt.Errorf("--threshold must be a finite number; got %v", *threshold))
	}
	if p := api.ValidateMCPReadinessAlertScope(*metric, *readinessScope); p != nil {
		return printErr("Invalid readiness environment", p)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	query, err := alertLogQuery(client, *slug, *logQuery, *savedSearch)
	if err != nil {
		return printErr("Saved log search unavailable", err)
	}
	if err := resolveAlertSubjects(client, *slug, sloID, syntheticCheck); err != nil {
		return printErr("Could not create alert rule", err)
	}
	resp, err := client.CreateAlertRuleInEnvironment(context.Background(), *slug, *environment, api.CreateAlertRuleRequest{
		MCPReadinessScope: *readinessScope, Name: *name,
		Enabled:                         enabled,
		Metric:                          *metric,
		Comparison:                      *comparison,
		Threshold:                       *threshold,
		WindowSpec:                      *windowSpec,
		EventSubscriptionID:             *eventSubscription,
		EdgeRuleID:                      *edgeRule,
		FailureSource:                   *failureSource,
		JobName:                         *jobName,
		CronID:                          *cronID,
		AgentName:                       *agentName,
		AgentScoreName:                  *scoreName,
		ChannelIDs:                      channels,
		CustomMetricName:                *customMetric,
		CustomMetricLabels:              labels,
		LogQuery:                        query,
		SLOID:                           *sloID,
		SyntheticCheckID:                *syntheticCheck,
		Action:                          ptrIfNonEmpty(*action),
		WebhookURL:                      *webhookURL,
		WebhookSecret:                   *webhookSecret,
		CooldownMinutes:                 cooldown,
		PostDeployRollbackWindowSeconds: &windowSeconds,
		NotifyResolved:                  *notifyResolved,
	})
	if err != nil {
		return printErr("Could not create alert rule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Alert rule %s created for app %s.", resp.ID, *slug)
	return 0
}

// resolveAlertSubjects replaces an SLO or check name with its id.
func resolveAlertSubjects(client *api.Client, slug string, sloID, checkID *string) (err error) {
	if *sloID != "" {
		if *sloID, err = resolveSLORef(context.Background(), client, slug, *sloID); err != nil {
			return err
		}
	}
	if *checkID != "" {
		*checkID, err = resolveSyntheticCheckRef(context.Background(), client, slug, *checkID)
	}
	return err
}

// requireAlertCreateFlags validates the presence + range of the
// required closed-set / range-constrained flags shared by
// cmdAlertAdd and cmdAlertUpdate. Returns (1, false) when the
// usage line should fire, (0, true) on success. Extracts the
// repeated presence check so both leaves stay under the
// 50-line handler cap (CLAUDE.md "Handlers ≤ 50 lines — extract").
func requireAlertCreateFlags(slug, name, metric, comparison, windowSpec, webhookURL, webhookSecret *string, threshold *float64, cooldown *int, hasChannels bool) (int, bool) {
	// ADR-749: with at least one --channel the webhook is optional, but a
	// half-specified webhook (URL without secret or vice versa) is not.
	webhookMissing := *webhookURL == "" || *webhookSecret == ""
	if hasChannels && *webhookURL == "" && *webhookSecret == "" {
		webhookMissing = false
	}
	fillLinkedApp(slug)
	if *slug == "" || *name == "" || *metric == "" || *comparison == "" ||
		*windowSpec == "" || webhookMissing || math.IsNaN(*threshold) {
		// The compacted usage line ends in "[flags]" and no longer shows the
		// webhook secret rule, so say what is missing (Hunt 14 H14-8).
		var missing []string
		for _, f := range []struct {
			flag  string
			unset bool
		}{
			{"--app", *slug == ""}, {"--name", *name == ""}, {"--metric", *metric == ""},
			{"--comparison", *comparison == ""}, {"--threshold", math.IsNaN(*threshold)}, {"--window-spec", *windowSpec == ""},
		} {
			if f.unset {
				missing = append(missing, f.flag)
			}
		}
		switch {
		case !webhookMissing:
		case *webhookURL != "" && *webhookSecret == "":
			missing = append(missing, "--webhook-secret or --webhook-secret-stdin (required with --webhook-url)")
		case *webhookSecret != "" && *webhookURL == "":
			missing = append(missing, "--webhook-url (required with a webhook secret)")
		default:
			missing = append(missing, "--webhook-url with --webhook-secret, or --channel")
		}
		_, _ = fmt.Fprintf(os.Stderr, "missing: %s\n", strings.Join(missing, ", "))
		PrintUsage(os.Stderr, "usage: gregale alert create [--app <slug>] --name <text> --metric <v> --comparison <op> --threshold <num> --window-spec <w> (--webhook-url <url> (--webhook-secret-stdin|--webhook-secret <s>) | --channel <id>...) [--failure-source <s>] [--job <name>] [--cron <id>] [--agent <name>] [--action <webhook|rollback|demote|promote>] [--cooldown-minutes N] [--enabled=false]", "alerts")
		return 1, false
	}
	if *cooldown < api.AlertRuleCooldownMinMinutes || *cooldown > api.AlertRuleCooldownMaxMinutes {
		return printErr("Invalid cooldown", fmt.Errorf("--cooldown-minutes %d outside [%d,%d]", *cooldown, api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes)), false
	}
	return 0, true
}

// validateAlertClosedSets checks the five closed-set enums shared by
// alerts add + update. Fires the APIError-style printErr on the
// first failure (consistent with the other leaves). On failure
// returns false; the caller returns 1.
func validateAlertClosedSets(metric, comparison, windowSpec, failureSource, action *string) bool {
	if !api.AllowedAlertRuleMetric(*metric) {
		return printErr("Invalid metric", invalidAlertMetricError(*metric)) == 0
	}
	if !api.AllowedAlertRuleComparison(*comparison) {
		return printErr("Invalid comparison", fmt.Errorf("--comparison %q must be one of gt|gte|lt|lte", *comparison)) == 0
	}
	if !api.AllowedAlertRuleWindowSpec(*windowSpec) {
		return printErr("Invalid window-spec", fmt.Errorf("--window-spec %q must be 5m|15m|1h|6h|24h|7d|15d", *windowSpec)) == 0
	}
	if *metric == "failed_invocations" {
		if *failureSource == "" {
			return printErr("Missing failure-source", fmt.Errorf("--failure-source is required when --metric=failed_invocations")) == 0
		}
		if !api.AllowedAlertRuleFailureSource(*failureSource) {
			return printErr("Invalid failure-source", fmt.Errorf("--failure-source %q must be any|cron|queue|delayed_task|async_invoke|inbound_webhook", *failureSource)) == 0
		}
	}
	if *action != "" && !api.AllowedAlertRuleAction(*action) {
		return printErr("Invalid action", fmt.Errorf("--action %q must be webhook|rollback|demote|promote", *action)) == 0
	}
	if !api.AlertRuleActionAllowedForMetric(*metric, *action) {
		return printErr("Invalid action", fmt.Errorf("this metric supports webhook action only")) == 0
	}
	return true
}

// cmdAlertInfo mirrors cmdAuditEventsGet — single id, multi-line
// labelled block, --json output.
func cmdAlertInfo(args []string) int {
	fs := newFlagSet("alerts info", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale alert get [--app <slug>] <alert-id>", "alerts")
		return 1
	}
	id := fs.Arg(0)
	if !alertIDPattern.MatchString(id) {
		return printErr("Invalid alert id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAlertRule(context.Background(), *slug, id)
	if err != nil {
		return printErr("Fetch failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	_, _ = fmt.Fprintf(osStdout, "id:           %s\n", resp.ID)
	_, _ = fmt.Fprintf(osStdout, "name:         %s\n", resp.Name)
	_, _ = fmt.Fprintf(osStdout, "enabled:      %t\n", resp.Enabled)
	_, _ = fmt.Fprintf(osStdout, "metric:       %s\n", resp.Metric)
	if resp.Metric == api.MetricMCPReadinessUnhealthy {
		label := resp.MCPReadinessScope
		if label == "" {
			label = "all environments"
		}
		_, _ = fmt.Fprintf(osStdout, "readiness environment: %s\n", label)
	}
	_, _ = fmt.Fprintf(osStdout, "comparison:   %s\n", resp.Comparison)
	_, _ = fmt.Fprintf(osStdout, "threshold:    %s\n", formatThreshold(resp.Threshold))
	_, _ = fmt.Fprintf(osStdout, "window_spec:  %s\n", resp.WindowSpec)
	if resp.FailureSource != "" {
		_, _ = fmt.Fprintf(osStdout, "failure_source: %s\n", resp.FailureSource)
	}
	if resp.JobName != "" {
		_, _ = fmt.Fprintf(osStdout, "job:          %s\n", resp.JobName)
	}
	if resp.CronID != "" {
		_, _ = fmt.Fprintf(osStdout, "cron:         %s\n", resp.CronID)
	}
	if resp.AgentName != "" {
		_, _ = fmt.Fprintf(osStdout, "agent:        %s\n", resp.AgentName)
	}
	if resp.AgentScoreName != "" {
		_, _ = fmt.Fprintf(osStdout, "score:        %s\n", resp.AgentScoreName)
	}
	if len(resp.ChannelIDs) > 0 {
		_, _ = fmt.Fprintf(osStdout, "channels:     %s\n", strings.Join(resp.ChannelIDs, ", "))
	}
	if resp.CustomMetricName != "" {
		_, _ = fmt.Fprintf(osStdout, "custom_metric: %s%s\n", resp.CustomMetricName, metricLabelSuffix(resp.CustomMetricLabels))
	}
	if resp.LogQuery != "" {
		_, _ = fmt.Fprintf(osStdout, "log_query:    %s\n", resp.LogQuery)
	}
	if resp.SLOID != "" {
		_, _ = fmt.Fprintf(osStdout, "slo:          %s\n", resp.SLOID)
	}
	if resp.SyntheticCheckID != "" {
		_, _ = fmt.Fprintf(osStdout, "synthetic_check: %s\n", resp.SyntheticCheckID)
	}
	_, _ = fmt.Fprintf(osStdout, "action:       %s\n", resp.Action)
	_, _ = fmt.Fprintf(osStdout, "webhook_url:  %s\n", resp.WebhookURL)
	_, _ = fmt.Fprintf(osStdout, "state:        %s\n", resp.State)
	_, _ = fmt.Fprintf(osStdout, "cooldown:     %d minutes\n", resp.CooldownMinutes)
	_, _ = fmt.Fprintf(osStdout, "post-deploy rollback window: %s\n", time.Duration(resp.PostDeployRollbackWindowSeconds)*time.Second)
	if resp.LastFiredAt != "" {
		_, _ = fmt.Fprintf(osStdout, "last_fired:   %s\n", resp.LastFiredAt)
	}
	// The rule row only says when it fired. Whether the webhook arrived is
	// on the delivery ledger. On production-us every delivery failed
	// ("namespace mismatch") while `alerts info` looked healthy.
	if deliveries, err := client.ListAlertRuleDeliveries(context.Background(), *slug, id, false, 1); err == nil && len(deliveries) > 0 {
		_, _ = fmt.Fprintf(osStdout, "last_delivery: %s\n", alertDeliverySummary(deliveries[0]))
	}
	return 0
}

// cmdAlertDeliveries lists a rule's delivery ledger, newest first.
func cmdAlertDeliveries(args []string) int {
	fs := newFlagSet("alerts deliveries", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose a rule and inspect recent webhook deliveries")
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	limit := fs.Int("limit", 20, "max deliveries (1..100)")
	includeTest := fs.Bool("include-test", false, "include test deliveries")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *interactive {
		invalid := fs.NArg() != 0
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "interactive" && f.Name != "app" {
				invalid = true
			}
		})
		if invalid {
			return printErr("Invalid interactive delivery flags", fmt.Errorf("use alerts deliveries --interactive with optional --app; choose the rule and delivery options in the flow"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", fmt.Errorf("use alerts deliveries ID --app APP for scripts"))
		}
		app, err := resolveReadAppTarget(*slug)
		if err != nil {
			return readAppTargetError(err)
		}
		return cmdAlertDeliveriesInteractive(app)
	}
	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 1 || *limit < 1 || *limit > 100 {
		PrintUsage(os.Stderr, "usage: gregale alert deliveries <alert-id> [--app <slug>] [--limit N] [--include-test]", "alerts")
		return 1
	}
	id := fs.Arg(0)
	if !alertIDPattern.MatchString(id) {
		return printErr("Invalid alert id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	deliveries, err := client.ListAlertRuleDeliveries(context.Background(), *slug, id, *includeTest, *limit)
	if err != nil {
		return printErr("Fetch failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(deliveries))
	}
	return renderAlertDeliveries(deliveries, *includeTest)
}

func renderAlertDeliveries(deliveries []api.AlertDeliveryResponse, includeTest bool) int {
	if len(deliveries) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No deliveries yet.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	header := "FIRED_AT\tSTATUS\tATTEMPTS\tHTTP\tOBSERVED\tERROR"
	if includeTest {
		header += "\tTEST"
	}
	_, _ = fmt.Fprintln(tw, header)
	for _, d := range deliveries {
		httpStatus, errText := "-", oneLine(d.LastError)
		if d.LastStatusCode > 0 {
			httpStatus = strconv.Itoa(d.LastStatusCode)
		}
		if errText == "" {
			errText = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s", d.FiredAt.UTC().Format(time.RFC3339), d.Status, d.AttemptCount, httpStatus, formatObserved(d.ObservedValue), errText)
		if includeTest {
			_, _ = fmt.Fprintf(tw, "\t%t", d.IsTest)
		}
		_, _ = fmt.Fprintln(tw)
	}
	_ = tw.Flush()
	return 0
}

// alertDeliverySummary is the one-line `alerts info` view of a delivery.
// alertDeliverySummary names when the receiver got the alert, not only when the
// rule fired: a delivery delayed behind retries read "delivered at <fire
// time>" (ADR-20261110090000).
func alertDeliverySummary(d api.AlertDeliveryResponse) string {
	at := d.FiredAt
	if !d.DeliveredAt.IsZero() {
		at = d.DeliveredAt
	}
	summary := fmt.Sprintf("%s at %s (", d.Status, at.UTC().Format(time.RFC3339))
	if !at.Equal(d.FiredAt) {
		summary += fmt.Sprintf("fired %s, ", d.FiredAt.UTC().Format(time.RFC3339))
	}
	summary += fmt.Sprintf("attempts %d", d.AttemptCount)
	if d.LastStatusCode > 0 {
		summary += fmt.Sprintf(", http %d", d.LastStatusCode)
	}
	summary += ")"
	if d.LastError != "" {
		summary += ": " + d.LastError
	}
	return summary
}

// cmdAlertUpdate mirrors cmdWebhookUpdate — pointer-everything so
// "omitted" (leave alone) is distinguishable from "zero" (clear).
// Closed-set fields validate locally. metric-family swap is NOT
// forbidden here — the CLI passes whatever the operator typed; the
// server's alert_rules_failure_source_xor_chk fires if it violates
// the constraint (alerts.go:118-123).
func cmdAlertUpdate(args []string) int {
	fs := newFlagSet("alerts update", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose an alert and edit its settings")
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	name := fs.String("name", "", "rule name (3..120 chars)")
	enabled := fs.Bool(flagNameEnabled, true, "enable/disable the rule")
	metric := fs.String("metric", "", "metric (closed set)")
	comparison := fs.String("comparison", "", "comparison (gt|gte|lt|lte)")
	threshold := fs.Float64("threshold", math.NaN(), "threshold (must be finite)")
	windowSpec := fs.String("window-spec", "", "window (5m|15m|1h|6h|24h|7d|15d)")
	action := fs.String(flagNameAction, "", "action (webhook|rollback|demote|promote)")
	webhookURL := fs.String("webhook-url", "", "webhook URL")
	webhookSecret := fs.String("webhook-secret", "", "webhook secret (compatibility; visible in argv; prefer --webhook-secret-stdin)")
	webhookSecretStdin := fs.Bool("webhook-secret-stdin", false, "read the replacement webhook secret from stdin")
	postWindow := fs.Duration("post-deploy-rollback-window", 0, "completed-release recovery window (0 off; up to 1h; requires rollback action)")
	cooldown := fs.Int(flagNameCooldownMinutes, api.AlertRuleDefaultCooldownMinutes, fmt.Sprintf("cooldown (%d..%d)", api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes))
	notifyResolved := fs.Bool(flagNameNotifyResolved, false, "send the webhook alert.resolved events (--notify-resolved=false turns them off)")
	jobName := fs.String("job", "", "job_failures: count only this job's failed runs (--job= clears)")
	cronID := fs.String("cron", "", "cron_missed_runs, or failed_invocations with failure source cron: watch only this cron (--cron= clears)")
	agentName := fs.String("agent", "", "agent_* rule: watch only this agent (--agent= clears)")
	scoreName := fs.String("score", "", "agent_run_score_avg or agent_trace_score_avg rule: average only this score (--score= clears)")
	// `alerts info|deliveries|rm <id> --app X` take the id first; update
	// stopped parsing at it and never saw --app (production-us hunt #4).
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *interactive {
		invalid := fs.NArg() != 0
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "interactive" && f.Name != "app" {
				invalid = true
			}
		})
		if invalid {
			return printErr("Invalid interactive update flags", fmt.Errorf("use alerts update --interactive with optional --app; choose settings in the flow"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", fmt.Errorf("use alerts update ID --app APP with explicit flags for scripts"))
		}
		app, err := resolveReadAppTarget(*slug)
		if err != nil {
			return readAppTargetError(err)
		}
		return cmdAlertUpdateInteractive(app)
	}

	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale alert update [--app <slug>] [--name <text>] [--enabled=false] [--metric <v>] [--comparison <op>] [--threshold <num>] [--window-spec <w>] [--action <webhook|rollback|demote|promote>] [--webhook-url <url>] [--webhook-secret-stdin|--webhook-secret <s>] [--cooldown-minutes N] [--job <name>] [--cron <id>] [--agent <name>] [--score <name>] <alert-id>", "alerts")
		return 1
	}
	if *webhookSecretStdin || *webhookSecret != "" {
		if err := resolveAlertSecret(webhookSecret, *webhookSecretStdin); err != nil {
			return printErr("Invalid webhook secret input", err)
		}
	}
	id := fs.Arg(0)
	if !alertIDPattern.MatchString(id) {
		return printErr("Invalid alert id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	if !validateAlertUpdateFlags(metric, comparison, windowSpec, action, threshold, cooldown) {
		return 1
	}
	// UpdateAlertRuleRequest is pointer-everything (pkg/api/alerts.go:124-134):
	// "omitted" (leave alone) is distinguishable from "zero" (clear).
	// fs.Visit tells us which flags the operator actually passed; without
	// it, --enabled defaulting to true would silently re-enable a disabled
	// rule on a rename-only update.
	enabledSet := false
	cooldownSet := false
	postWindowSet := false
	notifyResolvedSet := false
	jobSet, cronSet, agentSet, scoreSet := false, false, false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case flagNameEnabled:
			enabledSet = true
		case flagNameCooldownMinutes:
			cooldownSet = true
		case "post-deploy-rollback-window":
			postWindowSet = true
		case flagNameNotifyResolved:
			notifyResolvedSet = true
		case "job":
			jobSet = true
		case "cron":
			cronSet = true
		case "agent":
			agentSet = true
		case "score":
			scoreSet = true
		}
	})
	req := api.UpdateAlertRuleRequest{
		Name:          ptrIfNonEmpty(*name),
		Metric:        ptrIfNonEmpty(*metric),
		Comparison:    ptrIfNonEmpty(*comparison),
		Threshold:     thrIfFinite(*threshold),
		WindowSpec:    ptrIfNonEmpty(*windowSpec),
		Action:        ptrIfNonEmpty(*action),
		WebhookURL:    ptrIfNonEmpty(*webhookURL),
		WebhookSecret: ptrIfNonEmpty(*webhookSecret),
	}
	if jobSet {
		req.JobName = jobName
	}
	if cronSet {
		req.CronID = cronID
	}
	if agentSet {
		req.AgentName = agentName
	}
	if scoreSet {
		req.AgentScoreName = scoreName
	}
	if postWindowSet {
		seconds, err := alertRollbackWindowSeconds(*postWindow)
		if err != nil {
			return printErr("Invalid post-deploy rollback window", err)
		}
		req.PostDeployRollbackWindowSeconds = &seconds
	}
	if enabledSet {
		req.Enabled = enabled
	}
	if cooldownSet {
		req.CooldownMinutes = cooldown
	}
	if notifyResolvedSet {
		req.NotifyResolved = notifyResolved
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.UpdateAlertRule(context.Background(), *slug, id, req)
	if err != nil {
		return printErr("Could not update alert rule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Alert rule %s updated.", resp.ID)
	return 0
}

// validateAlertUpdateFlags is the update-shape twin of
// validateAlertClosedSets: every closed-set check is gated on
// non-empty (omitted != invalid), and the threshold finite-check
// is gated on non-NaN (the unset sentinel from flag.Float64).
// Extracted so cmdAlertUpdate stays under the 50-line handler cap.
func validateAlertUpdateFlags(metric, comparison, windowSpec, action *string, threshold *float64, cooldown *int) bool {
	if *metric != "" && !api.AllowedAlertRuleMetric(*metric) {
		return printErr("Invalid metric", invalidAlertMetricError(*metric)) == 0
	}
	if *comparison != "" && !api.AllowedAlertRuleComparison(*comparison) {
		return printErr("Invalid comparison", fmt.Errorf("--comparison %q must be one of gt|gte|lt|lte", *comparison)) == 0
	}
	if *windowSpec != "" && !api.AllowedAlertRuleWindowSpec(*windowSpec) {
		return printErr("Invalid window-spec", fmt.Errorf("--window-spec %q must be 5m|15m|1h|6h|24h|7d|15d", *windowSpec)) == 0
	}
	if *action != "" && !api.AllowedAlertRuleAction(*action) {
		return printErr("Invalid action", fmt.Errorf("--action %q must be webhook|rollback|demote|promote", *action)) == 0
	}
	if *metric != "" && *action != "" && !api.AlertRuleActionAllowedForMetric(*metric, *action) {
		return printErr("Invalid action", fmt.Errorf("this metric supports webhook action only")) == 0
	}
	if !math.IsNaN(*threshold) && !api.IsFiniteFloat(*threshold) {
		return printErr("Invalid threshold", fmt.Errorf("--threshold must be a finite number; got %v", *threshold)) == 0
	}
	if *cooldown < api.AlertRuleCooldownMinMinutes || *cooldown > api.AlertRuleCooldownMaxMinutes {
		return printErr("Invalid cooldown", fmt.Errorf("--cooldown-minutes %d outside [%d,%d]", *cooldown, api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes)) == 0
	}
	return true
}

// alertSecretWarnBytes is the length under which a signing secret is easy to
// guess. The server accepts shorter ones, so the CLI only says so.
const alertSecretWarnBytes = 16

func warnShortAlertSecret(secret string) {
	if secret != "" && len(secret) < alertSecretWarnBytes {
		PrintWarn(osStderr, "The webhook secret has %d characters; anyone who guesses it can forge alerts. Use at least %d random characters.", len(secret), alertSecretWarnBytes)
	}
}

func resolveAlertSecret(secret *string, fromStdin bool) error {
	if fromStdin && *secret != "" {
		return fmt.Errorf("--webhook-secret and --webhook-secret-stdin are mutually exclusive")
	}
	if fromStdin {
		body, err := io.ReadAll(io.LimitReader(osStdin, int64(api.AlertRuleWebhookSecretMaxBytes)+2))
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		*secret = strings.TrimSuffix(strings.TrimSuffix(string(body), "\n"), "\r")
		if len(*secret) > api.AlertRuleWebhookSecretMaxBytes {
			return fmt.Errorf("secret exceeds %d bytes", api.AlertRuleWebhookSecretMaxBytes)
		}
		if *secret == "" {
			return fmt.Errorf("stdin did not contain a secret")
		}
		return nil
	}
	if *secret == "" && stdinIsTTY() {
		value, err := readInteractivePassword(bufio.NewReader(osStdin), "Webhook signing secret: ")
		if err != nil {
			return fmt.Errorf("read secret: %w", err)
		}
		*secret = value
		return nil
	}
	if *secret != "" {
		PrintWarn(osStderr, "--webhook-secret is visible to shell history and process inspection; prefer --webhook-secret-stdin")
	}
	return nil
}

// cmdAlertRm mirrors cmdWebhookRm — 204 No Content on success.
func cmdAlertRm(args []string) int {
	fs := newFlagSet("alerts rm", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	// rm never prompts; --yes is accepted like webhooks rm (Hunt 12 H12-37).
	fs.Bool("yes", false, "accepted for consistency; rm does not prompt")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale alert delete [--app <slug>] <alert-id> [--yes]", "alerts")
		return 1
	}
	id := fs.Arg(0)
	if !alertIDPattern.MatchString(id) {
		return printErr("Invalid alert id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAlertRule(context.Background(), *slug, id); err != nil {
		return printErr("Could not delete alert rule", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": *slug, "id": id, "deleted": true}))
	}
	PrintOK(osStdout, "Alert rule %s deleted.", id)
	return 0
}

// cmdAlertRotateSecret mirrors cmdWebhookRotateSecret. The success
// message adapts for the alerts contract (alerts.go:227-233): the
// plaintext is server-minted and NEVER returned to the customer —
// there is no reveal flow, dashboard or otherwise. The CLI confirms
// the rotation succeeded and the operator provisions the new secret
// in the webhook receiver out-of-band (same wording as the Tier B
// webhook fix).
func cmdAlertRotateSecret(args []string) int {
	fs := newFlagSet("alerts rotate-secret", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (defaults to the linked app)")
	fromStdin := fs.Bool("from-stdin", false, "read the replacement secret from stdin")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	fillLinkedApp(slug)
	if *slug == "" || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale alert secret rotate [--app <slug>] --from-stdin <alert-id>", "alerts")
		return 1
	}
	id := fs.Arg(0)
	if !alertIDPattern.MatchString(id) {
		return printErr("Invalid alert id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	if !*fromStdin {
		return printErr("Missing secret", fmt.Errorf("--from-stdin is required"))
	}
	body, err := io.ReadAll(io.LimitReader(osStdin, int64(api.AlertRuleWebhookSecretMaxBytes)+2))
	if err != nil {
		return printErr("Could not read secret", err)
	}
	secret := strings.TrimSuffix(strings.TrimSuffix(string(body), "\n"), "\r")
	if len(secret) > api.AlertRuleWebhookSecretMaxBytes {
		return printErr("Invalid secret", fmt.Errorf("secret exceeds %d bytes", api.AlertRuleWebhookSecretMaxBytes))
	}
	if secret == "" {
		return printErr("Missing secret", fmt.Errorf("stdin did not contain a secret"))
	}
	warnShortAlertSecret(secret)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.RotateAlertRuleSecret(context.Background(), *slug, id, api.RotateAlertRuleSecretRequest{WebhookSecret: secret})
	if err != nil {
		return printErr("Rotate failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Alert rule %s secret rotated at %s (sealed=%s). Cutover is immediate; the receiver must already have the replacement.",
		id, out.RotatedAt, out.WebhookSecretSealedMasked)
	return 0
}

// alertIDPattern matches the 32-hex shape apid uses for alert rule
// ids. Same convention as webhookIDPattern (commands_webhooks.go:342).
var alertIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$|^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// formatThreshold renders a float threshold without scientific
// notation for the table view. Avoids the "%g" default which would
// render 0.0001 as "1e-04" — unhelpful for an alert rule the
// operator reads by eye.
func formatThreshold(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// formatObserved rounds a measured value to two decimals: an error rate of
// 25/26 printed as 96.15384615384616 (prod hunt 2026-11-21). Thresholds keep
// formatThreshold: they are what the owner typed.
func formatObserved(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// ptrIfNonEmpty returns nil for an empty string, else a pointer to
// the string. Mirrors the pattern in cmdWebhookUpdate for
// pointer-everything DTO fields — "omitted" must be distinguishable
// from "zero" on the wire.
func ptrIfNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// thrIfFinite returns nil for NaN (the unset sentinel from flag.Float64),
// else a pointer to the value. Symmetric to ptrIfNonEmpty for the
// threshold field which can't use empty-string as the sentinel.
func thrIfFinite(v float64) *float64 {
	if math.IsNaN(v) {
		return nil
	}
	return &v
}

func alertRollbackWindowSeconds(d time.Duration) (int, error) {
	if d < 0 || d > time.Duration(api.AlertRollbackMaxWindowSeconds)*time.Second || d%time.Second != 0 {
		return 0, fmt.Errorf("window must be a whole-second duration from 0 to 1h")
	}
	return int(d / time.Second), nil
}

// alertLogQuery is the rule's log_query: the explicit filters, or a copy of a
// saved search's filters (the rule keeps its copy if the search changes).
func alertLogQuery(client *Client, slug, query, saved string) (string, error) {
	if saved == "" {
		return query, nil
	}
	list, err := client.ListAppLogSavedSearches(context.Background(), slug)
	if err != nil {
		return "", err
	}
	for _, search := range list.Searches {
		if search.Name == saved {
			return search.Query, nil
		}
	}
	return "", fmt.Errorf("%s has no saved log search named %s (see gregale logs saved %s)", slug, saved, slug)
}

// invalidAlertMetricError names the metrics --metric accepts. It said only
// "not in the closed set", and `alert create --help` listed a subset (Hunt 32
// H32-18).
func invalidAlertMetricError(metric string) error {
	return fmt.Errorf("--metric %q is not a supported metric; use one of: %s", metric, strings.Join(api.AllowedAlertRuleMetrics, ", "))
}
