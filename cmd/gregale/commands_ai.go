// commands_ai.go — `gregale ai`: AI gateway settings, prices, per-app
// limits, usage and fallback routes on managed outbound integrations
// (ADR-988, ADR-989, ADR-990). Money is entered and shown in US dollars (ADR 20261019123822) and sent
// to the API as integer millicents; no floating point is involved.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const aiUsageText = "usage: gregale ai <policy|content-policy|app-limit|request-policy|guardrails|prices|catalog|models|credit|usage|users|customers|customer-limits|tags|tag-limits|traces|feedback|quality-alerts|deployments|routes|keys|alerts|logs|replay|evaluate|tokens|studies|task-canaries|dev> ..."

func cmdAI(args []string) int {
	parent, _ := lookupCliCommand("ai")
	if len(args) == 0 || hasHelpFlag(args[:1]) {
		PrintUsage(osStdout, aiUsageText, "ai")
		return boolToExit(len(args) == 0)
	}
	switch args[0] {
	case "policy":
		return cmdAIPolicy(args[1:])
	case "content-policy":
		return cmdAIContentPolicy(args[1:])
	case "app-limit":
		return cmdAIAppLimit(args[1:])
	case "request-policy":
		return cmdAIRequestPolicy(args[1:])
	case "prices":
		return cmdAIPrices(args[1:])
	case "usage":
		return cmdAIUsage(args[1:])
	case "catalog":
		return cmdAICatalog(args[1:])
	case "models":
		return cmdAIModels(args[1:])
	case "credit":
		return cmdAICredit(args[1:])
	case "users":
		return cmdAIUsers(args[1:])
	case "customers":
		return cmdAICustomers(args[1:])
	case "tags":
		return cmdAITags(args[1:])
	case "customer-limits":
		return cmdAICustomerLimits(args[1:])
	case "tag-limits":
		return cmdAITagLimits(args[1:])
	case "traces":
		return cmdAITraces(args[1:])
	case "feedback":
		return cmdAIFeedback(args[1:])
	case "quality-alerts":
		return cmdAIQualityAlerts(args[1:])
	case "deployments":
		return cmdAIDeployments(args[1:])
	case "routes":
		return cmdAIRoutes(args[1:])
	case "guardrails":
		return cmdAIGuardrails(args[1:])
	case "keys":
		return cmdAIKeys(args[1:])
	case "integrations":
		return cmdAIIntegrations(args[1:])
	case "alerts":
		return cmdAIAlerts(args[1:])
	case "logs":
		return cmdAILogs(args[1:])
	case "replay":
		return cmdAIReplay(args[1:])
	case "evaluate":
		return cmdAIEvaluate(args[1:])
	case "prompts":
		return cmdAIPrompts(args[1:])
	case "tokens":
		return cmdAITokens(args[1:])
	case "studies":
		return cmdAIStudies(args[1:])
	case "task-canaries":
		return cmdAITaskCanaries(args[1:])
	case "dev":
		return cmdAIDev(args[1:])
	}
	printCommandValidation(osStderr, "unknown ai subcommand %q\n", args[0])
	return unknownSubcommandChoices(osStderr, "ai", parent, args[0])
}

func boolToExit(failed bool) int {
	if failed {
		return 1
	}
	return 0
}

// parseUSDMillicents reads a non-negative US-dollar amount with at most five
// decimals ("12.5" is 1,250,000 millicents) using integer arithmetic only.
func parseUSDMillicents(value string) (int64, error) {
	whole, fraction, _ := strings.Cut(strings.TrimSpace(value), ".")
	if whole == "" && fraction == "" || len(fraction) > 5 || strings.HasPrefix(whole, "-") || strings.HasPrefix(whole, "+") {
		return 0, fmt.Errorf("%q is not a dollar amount with at most 5 decimals", value)
	}
	if whole == "" {
		whole = "0"
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || dollars > api.MaxOutboundAICostMillicents/100_000 {
		return 0, fmt.Errorf("%q is not a supported dollar amount", value)
	}
	fraction += strings.Repeat("0", 5-len(fraction))
	fractionMillicents, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a dollar amount", value)
	}
	return dollars*100_000 + fractionMillicents, nil
}

// optionalLimit applies a limit flag to a current value: "" keeps it,
// "none" clears it, anything else is parsed by parse.
func optionalLimit(flagValue string, current *int64, parse func(string) (int64, error)) (*int64, error) {
	switch strings.TrimSpace(flagValue) {
	case "":
		return current, nil
	case "none":
		return nil, nil
	}
	value, err := parse(flagValue)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func parseTokenCount(value string) (int64, error) {
	tokens, err := strconv.ParseInt(strings.ReplaceAll(value, "_", ""), 10, 64)
	if err != nil || tokens < 1 || tokens > api.MaxOutboundAITokensPerDay {
		return 0, fmt.Errorf("%q must be a token count from 1 to %d", value, api.MaxOutboundAITokensPerDay)
	}
	return tokens, nil
}

// findOutboundIntegration loads one integration's current settings so a
// partial `ai policy` change keeps the values it does not mention.
func findOutboundIntegration(ctx context.Context, client *api.Client, integrationID string) (api.OutboundIntegrationOffer, error) {
	offers, err := client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return api.OutboundIntegrationOffer{}, err
	}
	for _, offer := range offers.Items {
		if offer.ID == integrationID {
			return offer, nil
		}
	}
	return api.OutboundIntegrationOffer{}, fmt.Errorf("integration %s was not found on this account", integrationID)
}

// currentOutboundAIPolicy is the policy an integration has, so a change to
// one setting keeps the others.
func currentOutboundAIPolicy(current api.OutboundIntegrationOffer) api.PutOutboundAIPolicyRequest {
	return api.PutOutboundAIPolicyRequest{AIProvider: current.AIProvider, DailyTokenLimit: current.AIDailyTokenLimit,
		DailyCostLimitMillicents: current.AIDailyCostLimitMillicents, MonthlyCostLimitMillicents: current.AIMonthlyCostLimitMillicents,
		RequestLogEnabled: current.AIRequestLogEnabled, UserDailyTokenLimit: current.AIUserDailyTokenLimit,
		UserDailyCostLimitMillicents: current.AIUserDailyCostLimitMillicents, RequestLogContent: current.AIRequestLogContent,
		CustomerDailyTokenLimit: current.AICustomerDailyTokenLimit, CustomerDailyCostLimitMillicents: current.AICustomerDailyCostLimitMillicents,
		CustomerLimitsSet: true,
		LogExport:         current.AILogExport, AllowUnmetered: current.AIAllowUnmetered, AutoPromptCache: current.AIAutoPromptCache,
		TraceMaxCalls: current.AITraceMaxCalls, TraceMaxCostMillicents: current.AITraceMaxCostMillicents,
		TraceMaxRepeatedToolCalls: current.AITraceMaxRepeatedToolCalls, OnlineEvaluation: current.AIOnlineEvaluation,
		QualityAlerts: current.AIQualityAlerts, SemanticCache: current.AISemanticCache}
}

const aiPolicyUsage = "usage: gregale ai policy <integration-id> [--provider openai|anthropic|gemini|azure_openai|bedrock|vertex|off] " +
	"[--daily-tokens N|none] [--daily-cost USD|none] [--monthly-cost USD|none] [--request-log on|off] " +
	"[--request-log-content on|off] [--user-daily-tokens N|none] [--user-daily-cost USD|none] [--customer-daily-tokens N|none] " +
	"[--customer-daily-cost USD|none] [--log-export on|off] " +
	"[--allow-unmetered on|off] [--prompt-cache on|off] [--trace-max-calls N|none] [--trace-max-cost USD|none] " +
	"[--trace-max-repeated-tool-calls N|none] [--online-eval-percent N|none] [--online-eval-judge INTEGRATION-ID] " +
	"[--online-eval-model MODEL] [--online-eval-rubric TEXT|none] [--quality-alerts on|off] [--semantic-cache on|off] " +
	"[--semantic-threshold 0.85..0.99] [--semantic-embedding-integration INTEGRATION-ID] [--semantic-embedding-model MODEL] " +
	"[--semantic-share-users on|off]"

func cmdAIPolicy(args []string) int {
	fs := newFlagSet("ai policy", flag.ContinueOnError)
	provider := fs.String("provider", "", "AI provider: openai, anthropic, gemini, azure_openai, bedrock, vertex, or off")
	requestLog := fs.String("request-log", "", "log per-call metadata for 7 days: on or off")
	requestLogContent := fs.String("request-log-content", "", "also keep the first 32 KiB of each logged call's bodies for 3 days: on or off")
	dailyTokens := fs.String("daily-tokens", "", "UTC-day input+output token limit, or none")
	dailyCost := fs.String("daily-cost", "", "UTC-day cost limit in USD, or none")
	monthlyCost := fs.String("monthly-cost", "", "calendar-month cost limit in USD, or none")
	userDailyTokens := fs.String("user-daily-tokens", "", "each end user's UTC-day token limit, or none")
	userDailyCost := fs.String("user-daily-cost", "", "each end user's UTC-day cost limit in USD, or none")
	customerDailyTokens := fs.String("customer-daily-tokens", "", "each customer's UTC-day token limit, or none")
	customerDailyCost := fs.String("customer-daily-cost", "", "each customer's UTC-day cost limit in USD, or none")
	logExport := fs.String("log-export", "", "send each app call's metadata to the app's log drains: on or off")
	allowUnmetered := fs.String("allow-unmetered", "", "let through calls the gateway cannot meter, outside the caps: on or off")
	promptCache := fs.String("prompt-cache", "", "add prompt-cache breakpoints to Claude requests that carry none: on or off")
	traceCalls := fs.String("trace-max-calls", "", "calls each AI trace may make, or none")
	traceCost := fs.String("trace-max-cost", "", "cost each AI trace may reach in USD, or none")
	traceRepeats := fs.String("trace-max-repeated-tool-calls", "", "consecutive identical tool requests a trace may make, or none")
	evalPercent := fs.String("online-eval-percent", "", "share of answered app calls a judge model scores, 1 to 100, or none")
	evalJudge := fs.String("online-eval-judge", "", "the AI integration that runs the judge model")
	evalModel := fs.String("online-eval-model", "", "the judge model")
	evalRubric := fs.String("online-eval-rubric", "", "what a good answer does for this app, or none")
	qualityAlerts := fs.String("quality-alerts", "", "alert when a model's quality drifts from its previous 7 days: on or off")
	semantic := addSemanticCacheFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid ai policy arguments", errors.New(aiPolicyUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	current, err := findOutboundIntegration(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read integration", err)
	}
	req := currentOutboundAIPolicy(current)
	switch *provider {
	case "":
	case "off":
		req = api.PutOutboundAIPolicyRequest{}
	default:
		req.AIProvider = *provider
	}
	switch *requestLog {
	case "":
	case "on":
		req.RequestLogEnabled = true
	case "off":
		req.RequestLogEnabled, req.RequestLogContent = false, false
	default:
		return printErr("Invalid --request-log", errors.New("use on or off"))
	}
	switch *requestLogContent {
	case "":
	case "on":
		req.RequestLogContent = true
	case "off":
		req.RequestLogContent = false
	default:
		return printErr("Invalid --request-log-content", errors.New("use on or off"))
	}
	switch *logExport {
	case "":
	case "on":
		req.LogExport = true
	case "off":
		req.LogExport = false
	default:
		return printErr("Invalid --log-export", errors.New("use on or off"))
	}
	switch *allowUnmetered {
	case "":
	case "on":
		req.AllowUnmetered = true
	case "off":
		req.AllowUnmetered = false
	default:
		return printErr("Invalid --allow-unmetered", errors.New("use on or off"))
	}
	switch *promptCache {
	case "":
	case "on":
		req.AutoPromptCache = true
	case "off":
		req.AutoPromptCache = false
	default:
		return printErr("Invalid --prompt-cache", errors.New("use on or off"))
	}
	if req.DailyTokenLimit, err = optionalLimit(*dailyTokens, req.DailyTokenLimit, parseTokenCount); err == nil {
		if req.DailyCostLimitMillicents, err = optionalLimit(*dailyCost, req.DailyCostLimitMillicents, parseUSDMillicents); err == nil {
			req.MonthlyCostLimitMillicents, err = optionalLimit(*monthlyCost, req.MonthlyCostLimitMillicents, parseUSDMillicents)
		}
	}
	if err == nil {
		if req.UserDailyTokenLimit, err = optionalLimit(*userDailyTokens, req.UserDailyTokenLimit, parseTokenCount); err == nil {
			req.UserDailyCostLimitMillicents, err = optionalLimit(*userDailyCost, req.UserDailyCostLimitMillicents, parseUSDMillicents)
		}
	}
	if err == nil {
		if req.CustomerDailyTokenLimit, err = optionalLimit(*customerDailyTokens, req.CustomerDailyTokenLimit, parseTokenCount); err == nil {
			req.CustomerDailyCostLimitMillicents, err = optionalLimit(*customerDailyCost, req.CustomerDailyCostLimitMillicents, parseUSDMillicents)
		}
	}
	if err == nil {
		err = applyTraceLimits(&req, *traceCalls, *traceCost, *traceRepeats)
	}
	if err == nil {
		err = applyQualityPolicy(&req, *evalPercent, *evalJudge, *evalModel, *evalRubric, *qualityAlerts)
	}
	if err == nil {
		err = semantic.apply(&req)
	}
	if err != nil || !req.Valid() {
		return printErr("Invalid AI policy", errors.Join(err, errors.New("limits, log export, allow-unmetered and prompt-cache need a provider; tokens 1..1e11, costs up to USD 10,000,000; trace calls 1..1,000,000 and repeated tool calls 1..1,000; content capture needs the request log; online evaluations need content capture, a judge integration and model; the semantic cache needs an embedding integration and model")))
	}
	if err := client.SetOutboundIntegrationAIPolicy(context.Background(), fs.Arg(0), req); err != nil {
		return printErr("Could not update AI policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(req))
	}
	_, _ = fmt.Fprintf(osStdout, "AI policy updated for %s (provider=%s)\n", fs.Arg(0), displayProvider(req.AIProvider))
	return 0
}

// formatSaved renders what caching saved, which prompt-cache writes can
// make negative (ADR-1440).
func formatSaved(millicents int64) string {
	if millicents < 0 {
		return "-" + financialMoney(-millicents)
	}
	return financialMoney(millicents)
}

// formatMediaUsage lists a rollup's images, audio seconds and characters
// (ADR-997), video seconds (ADR-1432), built-in tool uses (ADR-1433) and
// audio tokens (ADR 20261019072722), or "-".
func formatMediaUsage(item api.OutboundAIUsageItem) string {
	var parts []string
	for _, count := range []struct {
		value int64
		unit  string
	}{{item.Images, "images"}, {item.AudioSeconds, "audio s"}, {item.Characters, "chars"}, {item.VideoSeconds, "video s"},
		{item.WebSearches, "web searches"}, {item.FileSearches, "file searches"}, {item.CodeSessionGB, "GB code sessions"},
		{item.InputAudioTokens, "audio in tokens"}, {item.OutputAudioTokens, "audio out tokens"}} {
		if count.value > 0 {
			parts = append(parts, strconv.FormatInt(count.value, 10)+" "+count.unit)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

func displayProvider(provider string) string {
	if provider == "" {
		return "off"
	}
	return provider
}

const aiAppLimitUsage = "usage: gregale ai app-limit <integration-id> --app <slug> --daily-tokens N|none"

func cmdAIAppLimit(args []string) int {
	fs := newFlagSet("ai app-limit", flag.ContinueOnError)
	slug := fs.String("app", "", "bound app slug (required)")
	dailyTokens := fs.String("daily-tokens", "", "the app's own UTC-day token limit, or none (required)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || *slug == "" || *dailyTokens == "" {
		return printErr("Invalid ai app-limit arguments", errors.New(aiAppLimitUsage))
	}
	limit, err := optionalLimit(*dailyTokens, nil, parseTokenCount)
	if err != nil {
		return printErr("Invalid --daily-tokens", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.SetOutboundBindingAIBudget(context.Background(), *slug, fs.Arg(0), limit); err != nil {
		return printErr("Could not update the app's AI token limit", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(api.PutOutboundBindingAIBudgetRequest{DailyTokenLimit: limit}))
	}
	_, _ = fmt.Fprintf(osStdout, "AI token limit for %s on %s: %s\n", *slug, fs.Arg(0), formatOptionalCount(limit))
	return 0
}

func formatOptionalCount(value *int64) string {
	if value == nil {
		return "none"
	}
	return strconv.FormatInt(*value, 10)
}

func formatOptionalMoney(value *int64) string {
	if value == nil {
		return "none"
	}
	return financialMoney(*value)
}

const aiUsageCommandText = "usage: gregale ai usage <integration-id> [--date YYYY-MM-DD]"

func cmdAIUsage(args []string) int {
	fs := newFlagSet("ai usage", flag.ContinueOnError)
	date := fs.String("date", "", "UTC day within the last 90 days (default today)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid ai usage arguments", errors.New(aiUsageCommandText))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	usage, err := client.GetOutboundIntegrationAIUsage(context.Background(), fs.Arg(0), *date)
	if err != nil {
		return printErr("Could not read AI usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(usage))
	}
	_, _ = fmt.Fprintf(osStdout, "Provider: %s   Day: %s   Tokens: %d / %s\n", displayProvider(usage.AIProvider), usage.UsageDate,
		usage.DailyTokenCount, formatOptionalCount(usage.DailyTokenLimit))
	_, _ = fmt.Fprintf(osStdout, "Cost today: %s / %s   %s month to date: %s / %s\n", financialMoney(usage.DailyCostMillicents),
		formatOptionalMoney(usage.DailyCostLimitMillicents), usage.Month, financialMoney(usage.MonthlyCostMillicents), formatOptionalMoney(usage.MonthlyCostLimitMillicents))
	// Callers are app IDs or "runs"; print slugs (prod hunt 2026-11-28).
	slugs := appSlugsByID(client)
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CALLER\tMODEL\tREQUESTS\tCACHE HITS\tERRORS\tINPUT\tCACHED\tOUTPUT\tMEDIA\tCOST\tSAVED\tQUALITY\tSCORE")
	var saved int64
	for _, item := range usage.Items {
		itemSaved := item.CacheSavedMillicents + item.PromptCacheSavedMillicents
		saved += itemSaved
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\t%s\n", aiCallerLabel(slugs, item.Caller), item.Model, item.Requests,
			item.CachedRequests, item.ErrorRequests, item.InputTokens, item.CachedInputTokens, item.OutputTokens, formatMediaUsage(item),
			financialMoney(item.CostMillicents), formatSaved(itemSaved), formatQuality(item), formatScore(item))
	}
	_ = tw.Flush()
	if saved != 0 {
		_, _ = fmt.Fprintf(osStdout, "Saved today by the response cache and prompt caching: %s\n", formatSaved(saved))
	}
	printAIEstimates(osStdout, usage.Items)
	return 0
}

// printAIEstimates lists the day's estimated calls by reason, and its free
// calls, when there are any.
func printAIEstimates(w io.Writer, items []api.OutboundAIUsageItem) {
	var free int64
	var estimates []api.OutboundAIUsageEstimate
	for _, item := range items {
		free += item.FreeRequests
		estimates = append(estimates, item.Estimates...)
	}
	if free > 0 {
		_, _ = fmt.Fprintf(w, "Free calls, such as counting tokens: %d\n", free)
	}
	estimates = api.SumOutboundAIEstimates(estimates)
	if len(estimates) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "\nEstimated, because the provider did not report the usage (included in the cost above):")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CALLS\tCOST\tWHY")
	for _, estimate := range estimates {
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\n", estimate.Requests, financialMoney(estimate.CostMillicents), api.OutboundAIEstimateText(estimate.Reason))
	}
	_ = tw.Flush()
}

// aiCallerLabel prints an app caller by slug; "runs" stays as is.
func aiCallerLabel(slugs map[string]string, caller string) string {
	if caller == "runs" {
		return caller
	}
	return appLabel(slugs, caller)
}
