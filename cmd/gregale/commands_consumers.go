package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// consumerVerbPositionals is the dispatcher's source of truth for the
// `gregale consumers` verb set and each verb's positional arguments.
var consumerVerbPositionals = map[string][]string{
	"list":                  {"slug"},
	"create":                {"slug"},
	"info":                  {"slug", "consumer-id"},
	"revoke":                {"slug", "consumer-id"},
	"keys":                  {"slug", "consumer-id"},
	"key-create":            {"slug", "consumer-id"},
	"key-revoke":            {"slug", "consumer-id", "key-id"},
	"usage":                 {"slug", "consumer-id"},
	"quote":                 {"slug", "consumer-id"},
	"completeness":          {"slug", "consumer-id"},
	"rate-cards":            {"slug"},
	"rate-card-create":      {"slug"},
	"statements":            {"slug", "consumer-id"},
	"statement-draft":       {"slug", "consumer-id"},
	"statement-show":        {"slug", "consumer-id", "statement-id"},
	"statement-finalize":    {"slug", "consumer-id", "statement-id"},
	"statement-handoff":     {"slug", "consumer-id", "statement-id"},
	"statement-export":      {"slug", "consumer-id", "statement-id"},
	"plans":                 {"slug"},
	"plan-create":           {"slug"},
	"plan-update":           {"slug"},
	"set-plan":              {"slug", "consumer-id"},
	"plan-history":          {"slug", "consumer-id"},
	"usage-alerts":          {"slug", "consumer-id"},
	"credits":               {"slug", "consumer-id"},
	"credit-grant":          {"slug", "consumer-id"},
	"credit-void":           {"slug", "consumer-id", "credit-id"},
	"spend-cap":             {"slug", "consumer-id"},
	"spend-cap-set":         {"slug", "consumer-id"},
	"spend-cap-delete":      {"slug", "consumer-id"},
	"trial":                 {"slug", "consumer-id"},
	"trial-set":             {"slug", "consumer-id"},
	"trial-end":             {"slug", "consumer-id"},
	"billing-policy":        {"slug"},
	"billing-policy-set":    {"slug"},
	"billing-policy-delete": {"slug"},
	"overdue-holds":         {"slug"},
	"signup":                {"slug"},
	"signup-set":            {"slug"},
	"signup-delete":         {"slug"},
	"signups":               {"slug"},
	"identities":            {"slug"},
	"identity-delete":       {"slug", "identity-id"},
}

const consumersUsage = "usage: gregale api consumer <list|create|info|revoke|keys|key-create|key-revoke|usage|quote|completeness|rate-cards|rate-card-create|statements|statement-draft|statement-show|statement-finalize|statement-handoff|statement-export|plans|plan-create|plan-update|set-plan|plan-history|usage-alerts|credits|credit-grant|credit-void|spend-cap|spend-cap-set|spend-cap-delete|trial|trial-set|trial-end|billing-policy|billing-policy-set|billing-policy-delete|overdue-holds|signup|signup-set|signup-delete|signups|identities|identity-delete> <slug> [consumer-id] [id] [flags]"

// consumerFlags holds every leaf flag; consumerVerbFlags decides which
// verb may set which, so a misplaced flag is a usage error, not ignored.
type consumerFlags struct {
	externalRef, name, scopes, expires   string
	environment                          string
	since, until                         string
	currency, effectiveFrom              string
	priceMillicents, includedUnits       int64
	periodStart, periodEnd, month        string
	waiverFile                           string
	invoiceID                            string
	customer, provider                   string
	amountMillicents                     int64
	monthlyCapMillicents                 int64
	note, unit, tierMode                 string
	trialDays                            int
	endsAt                               string
	blockOverdueAfterDays                int
	baseFeeMillicents, minimumMillicents int64
	prorateMonthlyFees                   bool
	tiers                                multiFlag
	weights                              multiFlag
	toolWeights, toolLimits, routeLimits multiFlag
	modelPrices                          multiFlag
	usageBreakdown                       bool
	plan                                 string
	maxPerMinute, maxPerMonth            int64
	members                              int
	alertAt                              string
	displayName, plans, keyScopes        string
	termsURL, returnURL                  string
	dailyLimit                           int
	disabled                             bool
	customerPlanChanges, customerClosing bool
	freePlan                             string
	oauthConsumers                       bool
	accountTools                         bool
}

var consumerVerbFlags = map[string][]string{
	// Revokes do not prompt; --yes, which scripts pass to every removal,
	// failed as an unknown flag (prod hunt r54).
	"revoke":             {"yes"},
	"key-revoke":         {"yes"},
	"list":               {"environment"},
	"create":             {"external-ref", "name", "trial-days", "environment"},
	"trial-set":          {"days", "ends-at"},
	"billing-policy-set": {"block-overdue-after-days"},
	"key-create":         {"name", "scopes", "expires"},
	"usage":              {"since", "until", "breakdown"},
	"quote":              {"since", "until", "breakdown"},
	"completeness":       {"period-start", "period-end", "month"},
	"rate-card-create":   {"currency", "price-millicents", "included-units", "tier", "weight", "tool-weight", "model-price", "plan", "effective-from", "unit", "tier-mode", "base-fee-millicents", "minimum-millicents", "prorate-monthly-fees"},
	"plan-create":        {"name", "max-requests-per-minute", "max-units-per-month", "alert-at", "route-limit", "tool-limit"},
	"plan-update":        {"plan", "max-requests-per-minute", "max-units-per-month", "alert-at", "route-limit", "tool-limit", "members"},
	"set-plan":           {"plan", "effective-from"},
	"statement-draft":    {"period-start", "period-end", "month", "waiver-file"},
	"statement-handoff":  {"invoice-id"},
	"statement-export":   {"customer", "provider"},
	"credit-grant":       {"currency", "amount-millicents", "expires", "note"},
	"spend-cap-set":      {"currency", "monthly-cap-millicents"},
	"signup-set":         {"display-name", "plans", "key-scopes", "terms-url", "return-url", "trial-days", "daily-limit", "disabled", "customer-plan-changes", "customer-closing", "free-plan", "oauth-consumers", "account-tools"},
}

// cmdConsumers manages an app's API consumers and their monetization:
// identities, keys, usage, rate cards, and usage statements.
func cmdConsumers(args []string) int {
	if len(args) == 0 {
		PrintUsage(osStderr, releasedUsage("consumers", consumersUsage), "consumers")
		return 1
	}
	verb := args[0]
	positionals, ok := consumerVerbPositionals[verb]
	if !ok || hiddenMonetizationVerb("consumers", verb) {
		PrintUsage(osStderr, releasedUsage("consumers", consumersUsage), "consumers")
		return 1
	}
	fs := newFlagSet("consumers "+verb, flag.ContinueOnError)
	var f consumerFlags
	fs.StringVar(&f.externalRef, "external-ref", "", "stable consumer reference (create)")
	fs.StringVar(&f.environment, "environment", "", "project environment whose consumers to list or create; omitted is production (list, create)")
	fs.StringVar(&f.name, "name", "", "consumer or key display name")
	fs.StringVar(&f.scopes, "scopes", "write", "comma-separated key scopes: read, write, admin, billing, mcp:<scope> (key-create)")
	fs.StringVar(&f.expires, "expires", "", "key or credit expiry, RFC3339 (key-create, credit-grant)")
	fs.StringVar(&f.since, "since", "", "usage window start (RFC3339)")
	fs.StringVar(&f.until, "until", "", "usage window end (RFC3339)")
	_ = fs.Bool("yes", false, "accepted for scripts; revoke does not prompt (revoke, key-revoke)")
	// A monetization verb is past hiddenMonetizationVerb already; a released
	// verb's monetization flags follow the account's release, read only for a
	// verb that has such flags.
	if slices.Contains(monetizationVerbs["consumers"], verb) ||
		len(monetizationFlags["consumers "+verb]) > 0 && monetizationForAccount() {
		registerConsumerMonetizationFlags(fs, &f)
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() != len(positionals) || !flagsWithin(fs, releasedVerbFlags("consumers", verb, consumerVerbFlags[verb])) {
		PrintUsage(osStderr, consumerVerbUsage(verb, positionals), "consumers")
		return 1
	}
	return runConsumers(verb, fs.Args(), f)
}

// registerConsumerMonetizationFlags defines the API monetization flags,
// which do not exist until monetization is released (ADR-20261018090210).
func registerConsumerMonetizationFlags(fs *flag.FlagSet, f *consumerFlags) {
	fs.Int64Var(&f.amountMillicents, "amount-millicents", 0, "prepaid credit in millicents; 100000 = 1.00 (credit-grant)")
	fs.Int64Var(&f.monthlyCapMillicents, "monthly-cap-millicents", -1, "monthly spend cap in millicents after prepaid credit; 0 allows prepaid usage only (spend-cap-set)")
	fs.StringVar(&f.note, "note", "", "note shown with the credit (credit-grant)")
	fs.IntVar(&f.trialDays, "trial-days", 0, "free trial length in days from the next minute (create)")
	fs.IntVar(&f.trialDays, "days", 0, "trial length in days from its start (trial-set)")
	fs.StringVar(&f.endsAt, "ends-at", "", "trial end, RFC3339 UTC minute (trial-set)")
	fs.IntVar(&f.blockOverdueAfterDays, "block-overdue-after-days", -1, "refuse consumers whose invoice is unpaid this many days after its due date (billing-policy-set)")
	fs.StringVar(&f.unit, "unit", "", "what the card prices: request (default), compute_second, response_megabyte or app:<meter> (rate-card-create)")
	fs.StringVar(&f.tierMode, "tier-mode", "", "how --tier steps price a month: graduated (default) or volume (rate-card-create)")
	fs.Int64Var(&f.baseFeeMillicents, "base-fee-millicents", 0, "fixed charge per consumer per UTC month; 100000 = 1.00 (rate-card-create)")
	fs.Int64Var(&f.minimumMillicents, "minimum-millicents", 0, "minimum usage charge per consumer per UTC month, topped up when usage costs less (rate-card-create)")
	fs.BoolVar(&f.prorateMonthlyFees, "prorate-monthly-fees", false, "scale the fee and minimum in a consumer's first month to the share left after it was created (rate-card-create)")
	fs.StringVar(&f.currency, "currency", "", "ISO-4217 currency, e.g. EUR (rate-card-create)")
	fs.Int64Var(&f.priceMillicents, "price-millicents", -1, "price per request in millicents; 100000 = 1.00 (rate-card-create)")
	fs.Int64Var(&f.includedUnits, "included-units", 0, "free requests per consumer per UTC calendar month (rate-card-create)")
	fs.Var(&f.tiers, "tier", "graduated step UP_TO:PRICE_MILLICENTS, repeatable; the last step's UP_TO is inf (rate-card-create)")
	fs.Var(&f.weights, "weight", "route weight \"METHOD /template=N\", repeatable; unlisted routes count 1 (rate-card-create)")
	fs.Var(&f.toolWeights, "tool-weight", "MCP tool weight TOOL=N, repeatable; the route \"MCP /tools/TOOL\" (rate-card-create)")
	fs.Var(&f.routeLimits, "route-limit", "per-consumer route cap \"METHOD /template=100/minute,5000/month\" or =none, repeatable (plan-create, plan-update)")
	fs.Var(&f.toolLimits, "tool-limit", "per-consumer MCP tool cap TOOL=1000/month or TOOL=none, repeatable (plan-create, plan-update)")
	fs.Var(&f.modelPrices, "model-price", "price override MODEL=MILLICENTS for a flat app meter (repeatable)")
	fs.BoolVar(&f.usageBreakdown, "breakdown", false, "show usage by route and meter")
	fs.StringVar(&f.effectiveFrom, "effective-from", "", "UTC minute the price starts, RFC3339 (default: next minute)")
	fs.StringVar(&f.periodStart, "period-start", "", "statement period start, RFC3339 UTC minute")
	fs.StringVar(&f.periodEnd, "period-end", "", "statement period end (exclusive), RFC3339 UTC minute")
	fs.StringVar(&f.month, "month", "", "statement calendar month YYYY-MM (instead of --period-start/--period-end)")
	fs.StringVar(&f.waiverFile, "waiver-file", "", "JSON approval for the exact model units on a held draft (statement-draft)")
	fs.StringVar(&f.invoiceID, "invoice-id", "", "your billing system's invoice reference (statement-handoff)")
	fs.StringVar(&f.customer, "customer", "", "provider customer: Stripe cus_…, Paddle ctm_… or Lago external ID (statement-export; default: the consumer's external_ref)")
	fs.StringVar(&f.provider, "provider", "", "billing provider: stripe, paddle or lago (statement-export; default stripe)")
	fs.StringVar(&f.plan, "plan", "", "consumer plan name; \"default\" is the app default plan")
	fs.Int64Var(&f.maxPerMinute, "max-requests-per-minute", -1, "plan limit: requests per consumer per minute; 0 is unlimited")
	fs.Int64Var(&f.maxPerMonth, "max-units-per-month", -1, "plan limit: weighted units per consumer per UTC month; 0 is unlimited")
	fs.IntVar(&f.members, "members", 0, "plan seats: how many members a consumer team on this plan may have (1 is a single user)")
	fs.StringVar(&f.alertAt, "alert-at", "", "comma-separated percentages of the monthly limit that fire consumer.usage_threshold webhooks; none clears")
	fs.StringVar(&f.displayName, "display-name", "", "name the sign-up page shows (signup-set)")
	fs.StringVar(&f.plans, "plans", "", "comma-separated plan names customers choose from; default offers the app default plan (signup-set)")
	fs.StringVar(&f.keyScopes, "key-scopes", "", "comma-separated scopes of the key a customer gets (signup-set; default write,billing)")
	fs.StringVar(&f.termsURL, "terms-url", "", "https URL customers accept before signing up (signup-set)")
	fs.StringVar(&f.returnURL, "return-url", "", "https URL the page links to after showing the key (signup-set)")
	fs.IntVar(&f.dailyLimit, "daily-limit", 0, "sign-ups per UTC day; default 100, at most 1000 (signup-set)")
	fs.BoolVar(&f.disabled, "disabled", false, "keep the settings but stop taking sign-ups (signup-set)")
	fs.BoolVar(&f.customerPlanChanges, "customer-plan-changes", false, "let customers switch between the offered plans with their own key (signup-set)")
	fs.BoolVar(&f.customerClosing, "customer-closing", false, "let customers close their account with their own key (signup-set)")
	fs.StringVar(&f.freePlan, "free-plan", "", "offered plan that charges nothing; joining it needs no card (signup-set)")
	fs.BoolVar(&f.oauthConsumers, "oauth-consumers", false, "people signed in through the app's MCP oauth-proxy issuer become consumers on --free-plan (signup-set)")
	fs.BoolVar(&f.accountTools, "account-tools", false, "add account_usage and account_plans tools to the MCP server for --oauth-consumers callers (signup-set)")
}

func consumerVerbUsage(verb string, positionals []string) string {
	usage := "usage: gregale api consumer " + verb
	for _, p := range positionals {
		usage += " <" + p + ">"
	}
	for _, name := range releasedVerbFlags("consumers", verb, consumerVerbFlags[verb]) {
		usage += " [--" + name + "]"
	}
	return usage
}

func runConsumers(verb string, args []string, f consumerFlags) int {
	request, err := buildConsumerRequest(verb, f)
	if err != nil {
		return printErr("Invalid consumers arguments", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := callConsumers(context.Background(), client, verb, args, f, request)
	if err != nil {
		return printErr("Consumers "+verb+" failed", err)
	}
	warnUsageGaps(context.Background(), client, verb, args, out)
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if err := printConsumersResult(osStdout, out); err != nil {
		return printErr("Could not print result", err)
	}
	return 0
}

// buildConsumerRequest validates flags and builds the request body before
// authentication, so argument mistakes never reach the API.
func buildConsumerRequest(verb string, f consumerFlags) (any, error) {
	if req, handled, err := buildConsumerCreditRequest(verb, f); handled {
		return req, err
	}
	if req, handled, err := buildConsumerControlRequest(verb, f); handled {
		return req, err
	}
	if req, handled, err := buildConsumerSignupRequest(verb, f); handled {
		return req, err
	}
	switch verb {
	case "create":
		if strings.TrimSpace(f.externalRef) == "" || strings.TrimSpace(f.name) == "" {
			return nil, errors.New("--external-ref and --name are required")
		}
		return api.CreateAPIConsumerRequest{ExternalRef: f.externalRef, Name: f.name, TrialDays: f.trialDays}, nil
	case "plan-create":
		if strings.TrimSpace(f.name) == "" {
			return nil, errors.New("--name is required")
		}
		return nil, nil
	case "plan-update":
		if f.plan == "" || f.plan == defaultPlanName || (f.maxPerMinute < 0 && f.maxPerMonth < 0 && f.alertAt == "" && len(f.routeLimits) == 0 && len(f.toolLimits) == 0 && f.members == 0) {
			return nil, errors.New("--plan and at least one of --max-requests-per-minute, --max-units-per-month, --alert-at, --route-limit, --tool-limit or --members are required")
		}
		return nil, nil
	case "set-plan":
		if f.plan == "" {
			return nil, errors.New("--plan is required; use \"default\" for the app default plan")
		}
		return nil, nil
	case "key-create":
		return buildConsumerKeyRequest(f)
	case "rate-card-create":
		return buildAppRateCardRequest(f)
	case "statement-draft", "completeness":
		start, end, err := statementPeriod(f.periodStart, f.periodEnd, f.month)
		if err != nil {
			return nil, err
		}
		request := api.CreateAPIConsumerUsageStatementRequest{PeriodStart: &start, PeriodEnd: &end}
		if f.waiverFile != "" {
			data, err := os.ReadFile(f.waiverFile)
			if err != nil {
				return nil, fmt.Errorf("read --waiver-file: %w", err)
			}
			if err := json.Unmarshal(data, &request.Waiver); err != nil {
				return nil, fmt.Errorf("decode --waiver-file: %w", err)
			}
			if request.Waiver == nil {
				return nil, errors.New("--waiver-file must contain a JSON object")
			}
		}
		return request, nil
	case "statement-export":
		return api.CreateStatementInvoiceRequest{Provider: strings.TrimSpace(f.provider), Customer: strings.TrimSpace(f.customer)}, nil
	case "statement-handoff":
		if strings.TrimSpace(f.invoiceID) == "" {
			return nil, errors.New("--invoice-id is required")
		}
		return api.ClaimAPIConsumerUsageStatementRequest{ExternalInvoiceID: f.invoiceID}, nil
	}
	return nil, nil
}

func buildConsumerKeyRequest(f consumerFlags) (api.CreateConsumerKeyRequest, error) {
	req := api.CreateConsumerKeyRequest{Name: f.name}
	if strings.TrimSpace(f.name) == "" {
		return req, errors.New("--name is required")
	}
	for _, scope := range strings.Split(f.scopes, ",") {
		scope = strings.TrimSpace(scope)
		if scope != "read" && scope != "write" && scope != "admin" && scope != api.ConsumerScopeBilling && !api.ValidConsumerKeyMCPScope(scope) {
			return req, fmt.Errorf("unknown scope %q; use read, write, admin, billing, or mcp:<scope>", scope)
		}
		req.Scopes = append(req.Scopes, scope)
	}
	if f.expires != "" {
		at, err := time.Parse(time.RFC3339, f.expires)
		if err != nil {
			return req, fmt.Errorf("--expires: %w", err)
		}
		req.ExpiresAt = &at
	}
	return req, nil
}

// buildAppRateCardRequest builds a flat, allowance, or graduated card. A
// ladder replaces the flat price and allowance, so they cannot be combined.
func buildAppRateCardRequest(f consumerFlags) (api.CreateAPIConsumerRateCardRequest, error) {
	req, err := buildPricingRequest(f)
	if err != nil {
		return req, err
	}
	req.Unit, req.TierMode = strings.TrimSpace(f.unit), strings.TrimSpace(f.tierMode)
	req.BaseFeeMillicentsPerMonth, req.MinimumMillicentsPerMonth = f.baseFeeMillicents, f.minimumMillicents
	req.ProrateMonthlyFees = f.prorateMonthlyFees
	req.RouteWeights, err = parseRouteWeights(f.weights)
	if err == nil {
		req.RouteWeights, err = parseToolWeights(req.RouteWeights, f.toolWeights)
	}
	if err != nil || len(f.modelPrices) == 0 {
		return req, err
	}
	req.ModelPrices = make(map[string]int64, len(f.modelPrices))
	for _, entry := range f.modelPrices {
		model, raw, ok := strings.Cut(entry, "=")
		model = strings.TrimSpace(model)
		price, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if !ok || err != nil || model == "" || price < 0 {
			return req, fmt.Errorf("--model-price %q: use MODEL=MILLICENTS with a non-negative price", entry)
		}
		if _, exists := req.ModelPrices[model]; exists {
			return req, fmt.Errorf("--model-price %q: model given twice", entry)
		}
		req.ModelPrices[model] = price
	}
	return req, nil
}

// parseRouteWeights reads "METHOD /template=N" entries; the server checks
// route shape and weight bounds so the rules live in one place.
func parseRouteWeights(entries []string) (map[string]int64, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	weights := make(map[string]int64, len(entries))
	for _, entry := range entries {
		at := strings.LastIndex(entry, "=")
		if at < 0 {
			return nil, fmt.Errorf("--weight %q: use \"METHOD /template=N\"", entry)
		}
		route := strings.TrimSpace(entry[:at])
		weight, err := strconv.ParseInt(strings.TrimSpace(entry[at+1:]), 10, 64)
		if err != nil || route == "" {
			return nil, fmt.Errorf("--weight %q: use \"METHOD /template=N\"", entry)
		}
		if _, dup := weights[route]; dup {
			return nil, fmt.Errorf("--weight %q: route given twice", entry)
		}
		weights[route] = weight
	}
	return weights, nil
}

func buildPricingRequest(f consumerFlags) (api.CreateAPIConsumerRateCardRequest, error) {
	if len(f.tiers) == 0 {
		req, err := buildRateCardRequest(f.currency, f.priceMillicents, f.effectiveFrom)
		if err == nil && f.includedUnits < 0 {
			err = errors.New("--included-units must be non-negative")
		}
		req.IncludedUnitsPerMonth = f.includedUnits
		return req, err
	}
	if f.priceMillicents != -1 || f.includedUnits != 0 {
		return api.CreateAPIConsumerRateCardRequest{}, errors.New("use --tier steps or --price-millicents/--included-units, not both")
	}
	req, err := buildRateCardRequest(f.currency, 0, f.effectiveFrom)
	if err != nil {
		return req, err
	}
	req.Tiers, err = parseRateCardTiers(f.tiers)
	return req, err
}

// parseRateCardTiers reads UP_TO:PRICE_MILLICENTS steps; the server checks
// the ladder's shape so the rules live in one place.
func parseRateCardTiers(steps []string) ([]api.APIConsumerRateCardTier, error) {
	tiers := make([]api.APIConsumerRateCardTier, 0, len(steps))
	for _, step := range steps {
		bound, price, ok := strings.Cut(step, ":")
		if !ok {
			return nil, fmt.Errorf("--tier %q: use UP_TO:PRICE_MILLICENTS", step)
		}
		var tier api.APIConsumerRateCardTier
		var err error
		if tier.PriceMillicentsPerUnit, err = strconv.ParseInt(strings.TrimSpace(price), 10, 64); err != nil {
			return nil, fmt.Errorf("--tier %q: price: %w", step, err)
		}
		if bound = strings.TrimSpace(bound); bound != "inf" {
			upTo, err := strconv.ParseInt(bound, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("--tier %q: up_to must be a number or inf: %w", step, err)
			}
			tier.UpTo = &upTo
		}
		tiers = append(tiers, tier)
	}
	return tiers, nil
}

// formatRateCardPrice summarizes a card's pricing in one line.
func formatRateCardPrice(c api.APIConsumerRateCardResponse) string {
	if len(c.Tiers) == 0 {
		return formatMillicents(c.Currency, c.PriceMillicentsPerUnit)
	}
	parts := make([]string, 0, len(c.Tiers))
	for _, tier := range c.Tiers {
		bound := "above"
		if tier.UpTo != nil {
			bound = "to " + strconv.FormatInt(*tier.UpTo, 10)
		}
		parts = append(parts, bound+": "+formatMillicents(c.Currency, tier.PriceMillicentsPerUnit))
	}
	return strings.Join(parts, "; ")
}

// buildRateCardRequest is shared by app and platform-tenant rate cards,
// whose request bodies have the same shape.
func buildRateCardRequest(currency string, priceMillicents int64, effectiveFrom string) (api.CreateAPIConsumerRateCardRequest, error) {
	req := api.CreateAPIConsumerRateCardRequest{Currency: strings.ToUpper(strings.TrimSpace(currency)), PriceMillicentsPerUnit: priceMillicents}
	if len(req.Currency) != 3 {
		return req, errors.New("--currency must be a three-letter ISO-4217 code")
	}
	if priceMillicents < 0 {
		return req, errors.New("--price-millicents is required and must be non-negative")
	}
	if effectiveFrom != "" {
		at, err := time.Parse(time.RFC3339, effectiveFrom)
		if err != nil {
			return req, fmt.Errorf("--effective-from: %w", err)
		}
		at = at.UTC()
		if !at.Equal(at.Truncate(time.Minute)) {
			return req, errors.New("--effective-from must be a whole UTC minute")
		}
		req.EffectiveFrom = &at
	}
	return req, nil
}

// statementPeriod resolves either an explicit UTC-minute period or a
// calendar month into the [start, end) window statements are keyed by.
func statementPeriod(startText, endText, month string) (time.Time, time.Time, error) {
	if month != "" {
		if startText != "" || endText != "" {
			return time.Time{}, time.Time{}, errors.New("use --month or --period-start/--period-end, not both")
		}
		start, err := time.Parse("2006-01", month)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("--month must be YYYY-MM: %w", err)
		}
		return start.UTC(), start.UTC().AddDate(0, 1, 0), nil
	}
	if startText == "" || endText == "" {
		return time.Time{}, time.Time{}, errors.New("--month or both --period-start and --period-end are required")
	}
	start, err := time.Parse(time.RFC3339, startText)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("--period-start: %w", err)
	}
	end, err := time.Parse(time.RFC3339, endText)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("--period-end: %w", err)
	}
	start, end = start.UTC(), end.UTC()
	if !start.Equal(start.Truncate(time.Minute)) || !end.Equal(end.Truncate(time.Minute)) || !end.After(start) {
		return time.Time{}, time.Time{}, errors.New("the period must be whole UTC minutes with --period-end after --period-start")
	}
	return start, end, nil
}

func callConsumers(ctx context.Context, client *Client, verb string, args []string, f consumerFlags, request any) (any, error) {
	slug := args[0]
	if out, handled, err := callConsumerPlans(ctx, client, verb, args, f); handled {
		return out, err
	}
	if out, handled, err := callConsumerCredits(ctx, client, verb, args, request); handled {
		return out, err
	}
	if out, handled, err := callConsumerControls(ctx, client, verb, args, request); handled {
		return out, err
	}
	if out, handled, err := callConsumerSignup(ctx, client, verb, args, f, request); handled {
		return out, err
	}
	switch verb {
	case "list":
		return client.ListAPIConsumersInEnvironment(ctx, slug, f.environment)
	case "create":
		return client.CreateAPIConsumerInEnvironment(ctx, slug, f.environment, request.(api.CreateAPIConsumerRequest))
	case "info":
		return client.GetAPIConsumer(ctx, slug, args[1])
	case "revoke":
		return client.RevokeAPIConsumer(ctx, slug, args[1])
	case "keys":
		return client.ListConsumerKeys(ctx, slug, args[1])
	case "key-create":
		return client.CreateConsumerKey(ctx, slug, args[1], request.(api.CreateConsumerKeyRequest))
	case "key-revoke":
		return client.RevokeConsumerKey(ctx, slug, args[1], args[2])
	case "usage":
		return client.GetAPIConsumerUsage(ctx, slug, args[1], api.APIConsumerUsageOptions{Since: f.since, Until: f.until, Breakdown: f.usageBreakdown})
	case "quote":
		return client.GetAPIConsumerUsageQuote(ctx, slug, args[1], api.APIConsumerUsageOptions{Since: f.since, Until: f.until, Breakdown: f.usageBreakdown})
	case "completeness":
		period := request.(api.CreateAPIConsumerUsageStatementRequest)
		return client.GetAPIConsumerUsageCompleteness(ctx, slug, args[1], *period.PeriodStart, *period.PeriodEnd)
	case "rate-cards":
		return client.ListAPIConsumerRateCards(ctx, slug)
	case "rate-card-create":
		req := request.(api.CreateAPIConsumerRateCardRequest)
		if f.plan != "" && f.plan != defaultPlanName {
			planID, err := resolvePlanID(ctx, client, slug, f.plan)
			if err != nil {
				return nil, err
			}
			req.PlanID = planID
		}
		return client.CreateAPIConsumerRateCard(ctx, slug, req)
	}
	return callConsumerStatements(ctx, client, verb, args, request)
}

func callConsumerStatements(ctx context.Context, client *Client, verb string, args []string, request any) (any, error) {
	slug, consumerID := args[0], args[1]
	switch verb {
	case "statements":
		return client.ListAPIConsumerUsageStatements(ctx, slug, consumerID)
	case "statement-draft":
		return client.CreateAPIConsumerUsageStatement(ctx, slug, consumerID, request.(api.CreateAPIConsumerUsageStatementRequest))
	case "statement-show":
		return client.GetAPIConsumerUsageStatement(ctx, slug, consumerID, args[2])
	case "statement-finalize":
		return client.FinalizeAPIConsumerUsageStatement(ctx, slug, consumerID, args[2])
	case "statement-handoff":
		return client.ClaimAPIConsumerUsageStatement(ctx, slug, consumerID, args[2], request.(api.ClaimAPIConsumerUsageStatementRequest))
	case "statement-export":
		return client.ExportAPIConsumerUsageStatementInvoice(ctx, slug, consumerID, args[2], request.(api.CreateStatementInvoiceRequest))
	}
	return nil, fmt.Errorf("unknown consumers verb %q", verb)
}

// warnUsageGaps checks a drafted or finalized statement's period against
// request telemetry (ADR-954) and warns on stderr when telemetry saw
// successful requests the billing ledger lacks. It is advisory: a failed
// check never fails the command.
func warnUsageGaps(ctx context.Context, client *Client, verb string, args []string, out any) {
	statement, ok := out.(api.APIConsumerUsageStatementResponse)
	if !ok || (verb != "statement-draft" && verb != "statement-finalize") {
		return
	}
	check, err := client.GetAPIConsumerUsageCompleteness(ctx, args[0], args[1], statement.PeriodStart, statement.PeriodEnd)
	if err != nil || check.Status != "gaps_detected" {
		return
	}
	_, _ = fmt.Fprintf(osStderr, "Warning: request telemetry saw at least %d successful requests this statement does not bill (%s – %s).\n"+
		"Run `gregale api consumer completeness %s %s --period-start %s --period-end %s` before invoicing.\n",
		check.MissingRequests, check.CheckedFrom.Format(time.RFC3339), check.CheckedUntil.Format(time.RFC3339),
		args[0], args[1], statement.PeriodStart.Format(time.RFC3339), statement.PeriodEnd.Format(time.RFC3339))
}

// formatMillicents renders an exact amount (100,000 millicents per currency
// unit) without floats, keeping sub-cent precision when present.
func formatMillicents(currency string, millicents int64) string {
	if currency == "" {
		currency = "---"
	}
	sign := ""
	if millicents < 0 {
		sign, millicents = "-", -millicents
	}
	fraction := strings.TrimRight(fmt.Sprintf("%05d", millicents%100000), "0")
	// Show at least the currency's own decimals (ADR-20261019100330).
	digits, _ := api.CurrencyMinorExponent(currency)
	for len(fraction) < digits {
		fraction += "0"
	}
	if fraction == "" {
		return fmt.Sprintf("%s %s%d", currency, sign, millicents/100000)
	}
	return fmt.Sprintf("%s %s%d.%s", currency, sign, millicents/100000, fraction)
}

func statementRevisionLabel(revision int, status string) string {
	return fmt.Sprintf("r%d %s", revision, status)
}

func printConsumersResult(w io.Writer, out any) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	switch v := out.(type) {
	case api.APIConsumerListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tEXTERNAL REF\tNAME\tSTATUS")
		for _, c := range v.Consumers {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.ID, c.ExternalRef, c.Name, c.Status)
		}
	case api.APIConsumerResponse:
		_, _ = fmt.Fprintf(tw, "Consumer\t%s\nExternal ref\t%s\nName\t%s\nStatus\t%s\n", v.ID, v.ExternalRef, v.Name, v.Status)
	case api.ConsumerKeyListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tNAME\tPREFIX\tSCOPES\tSTATUS")
		for _, k := range v.Keys {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", k.ID, k.Name, k.Prefix, strings.Join(k.Scopes, ","), consumerKeyStatus(k))
		}
	case api.ConsumerKeyResponse:
		_, _ = fmt.Fprintf(tw, "Key\t%s\nName\t%s\nScopes\t%s\nStatus\t%s\n", v.ID, v.Name, strings.Join(v.Scopes, ","), consumerKeyStatus(v))
		if v.Key != "" {
			_, _ = fmt.Fprintf(tw, "Secret\t%s\t(shown once; store it now)\n", v.Key)
		}
	default:
		return printConsumerBillingResult(tw, out)
	}
	return tw.Flush()
}

func consumerKeyStatus(k api.ConsumerKeyResponse) string {
	switch {
	case k.RevokedAt != nil:
		return "revoked"
	case k.ExpiresAt != nil && !k.ExpiresAt.After(time.Now()):
		return "expired"
	}
	return "active"
}

func consumerMeterRouteLabel(route string) string {
	if route == "" {
		return "Unattributed requests"
	}
	return route
}

func printConsumerQuoteLine(tw *tabwriter.Writer, label, currency string, line api.APIConsumerQuoteBreakdown) {
	if line.RateCardID == "" {
		if line.WaivedUnits > 0 {
			_, _ = fmt.Fprintf(tw, "%s\t%d waived units, %d unpriced units\n", label, line.WaivedUnits, line.BillableUnits-line.WaivedUnits)
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t%d unpriced units\n", label, line.BillableUnits)
		}
		return
	}
	_, _ = fmt.Fprintf(tw, "%s\t%d units, %d included, %d charged at %d millicents per unit\t%s\n",
		label, line.BillableUnits, line.IncludedUnits, line.ChargedUnits, line.PriceMillicentsPerUnit,
		formatMillicents(currency, line.AmountMillicents))
}

func printConsumerBillingResult(tw *tabwriter.Writer, out any) error {
	if printConsumerPlanResult(tw, out) || printConsumerCreditResult(tw, out) || printConsumerSignupResult(tw, out) {
		return tw.Flush()
	}
	switch v := out.(type) {
	case api.APIConsumerUsageResponse:
		_, _ = fmt.Fprintf(tw, "Window\t%s – %s\nRequests\t%d\nErrors\t%d\nBillable units\t%d\n",
			v.PeriodStart.Format(time.RFC3339), v.PeriodEnd.Format(time.RFC3339), v.RequestCount, v.ErrorCount, v.BillableUnits)
		for _, route := range v.RouteBreakdown {
			_, _ = fmt.Fprintf(tw, "Route\t%s\t%d billable requests\n", consumerMeterRouteLabel(route.Route), route.BillableRequests)
		}
		for _, meter := range v.MeterBreakdown {
			_, _ = fmt.Fprintf(tw, "Meter\t%s\t%d reported units\n", meter.Meter, meter.Units)
		}
	case api.APIConsumerUsageQuoteResponse:
		_, _ = fmt.Fprintf(tw, "Window\t%s – %s\nBillable units\t%d\nUnpriced units\t%d\nEstimate\t%s\n",
			v.PeriodStart.Format(time.RFC3339), v.PeriodEnd.Format(time.RFC3339), v.BillableUnits, v.UnpricedUnits, formatMillicents(v.Currency, v.AmountMillicents))
		for _, line := range v.RouteBreakdown {
			printConsumerQuoteLine(tw, consumerMeterRouteLabel(line.Route), v.Currency, line)
		}
		for _, line := range v.MeterBreakdown {
			label := line.Unit
			if line.Model != "" {
				label += " (" + line.Model + ")"
			}
			printConsumerQuoteLine(tw, label, v.Currency, line)
		}
	case api.APIConsumerRateCardListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tEFFECTIVE FROM\tPRICE PER REQUEST\tINCLUDED PER MONTH")
		for _, c := range v.RateCards {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", c.ID, c.EffectiveFrom.Format(time.RFC3339), formatRateCardPrice(c), c.IncludedUnitsPerMonth)
		}
	case api.APIConsumerRateCardResponse:
		_, _ = fmt.Fprintf(tw, "Rate card\t%s\nEffective from\t%s\nPrice per request\t%s\nIncluded per month\t%d requests per consumer\n",
			v.ID, v.EffectiveFrom.Format(time.RFC3339), formatRateCardPrice(v), v.IncludedUnitsPerMonth)
		routes := slices.Sorted(maps.Keys(v.RouteWeights))
		for _, route := range routes {
			_, _ = fmt.Fprintf(tw, "Route weight\t%s = %d units\n", route, v.RouteWeights[route])
		}
		for _, model := range slices.Sorted(maps.Keys(v.ModelPrices)) {
			_, _ = fmt.Fprintf(tw, "Model price\t%s = %d millicents per unit\n", model, v.ModelPrices[model])
		}
	case api.APIConsumerUsageStatementListResponse:
		_, _ = fmt.Fprintln(tw, "ID\tPERIOD START\tPERIOD END\tREVISION\tUNITS\tAMOUNT")
		for _, s := range v.Statements {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", s.ID, s.PeriodStart.Format(time.RFC3339), s.PeriodEnd.Format(time.RFC3339),
				statementRevisionLabel(s.Revision, s.Status), s.BillableUnits, formatMillicents(s.Currency, s.AmountMillicents))
		}
	case api.APIConsumerUsageStatementResponse:
		printStatementSummary(tw, v.ID, v.PeriodStart, v.PeriodEnd, v.Revision, v.Status, v.Currency, v.BillableUnits, v.UnpricedUnits, v.AmountMillicents)
		var charged, waived int64
		for _, bucket := range v.Buckets {
			charged += bucket.ChargedUnits
			waived += bucket.WaivedUnits
		}
		if waived > 0 {
			_, _ = fmt.Fprintf(tw, "Waived units\t%d\n", waived)
		}
		if v.Waiver != nil {
			_, _ = fmt.Fprintf(tw, "Waiver source\t%s\nWaiver reason\t%s\n", v.Waiver.SourceStatementID, v.Waiver.Reason)
		}
		if priced := v.BillableUnits - v.UnpricedUnits - waived; charged != priced {
			_, _ = fmt.Fprintf(tw, "Charged units\t%d\t(the monthly allowance covers the rest; an adjustment can charge units that were free before)\n", charged)
		}
		if v.CreditAppliedMillicents > 0 {
			_, _ = fmt.Fprintf(tw, "Prepaid credit\t%s\nAmount due\t%s\n", formatMillicents(v.Currency, -v.CreditAppliedMillicents),
				formatMillicents(v.Currency, v.AmountDueMillicents))
		}
	case api.APIConsumerUsageCompletenessResponse:
		printUsageCompleteness(tw, v)
	case api.StatementInvoiceExportResponse:
		printStatementInvoiceExport(tw, v)
	case api.APIConsumerUsageStatementHandoffResponse:
		_, _ = fmt.Fprintf(tw, "Statement\t%s\nInvoice\t%s\nAmount\t%s\n", v.StatementID, v.ExternalInvoiceID, formatMillicents(v.Currency, v.AmountMillicents))
	default:
		if err := writeJSONTo(tw, out); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// printStatementSummary renders the fields app and tenant statements share,
// and says what a revision means so an adjustment is not billed as a total.
func printStatementSummary(tw *tabwriter.Writer, id string, start, end time.Time, revision int, status, currency string, units, unpriced, amount int64) {
	_, _ = fmt.Fprintf(tw, "Statement\t%s\nPeriod\t%s – %s\nRevision\t%s\nBillable units\t%d\nAmount\t%s\n",
		id, start.Format(time.RFC3339), end.Format(time.RFC3339), statementRevisionLabel(revision, status), units, formatMillicents(currency, amount))
	if unpriced > 0 {
		_, _ = fmt.Fprintf(tw, "Unpriced units\t%d\t(add a rate card, then draft again before finalizing)\n", unpriced)
	}
	if revision > 1 && status != "superseded" {
		_, _ = fmt.Fprintf(tw, "Note\tthis revision bills only units not covered by earlier finalized revisions\n")
	}
}

// printUsageCompleteness explains a completeness check (ADR-954) in terms
// of what the operator should do before invoicing.
func printUsageCompleteness(tw *tabwriter.Writer, v api.APIConsumerUsageCompletenessResponse) {
	_, _ = fmt.Fprintf(tw, "Status\t%s\n", v.Status)
	if !v.CheckedUntil.After(v.CheckedFrom) {
		_, _ = fmt.Fprintf(tw, "Note\tno settled hours within request telemetry's 14-day retention to check\n")
		return
	}
	_, _ = fmt.Fprintf(tw, "Checked\t%s – %s\nBilled successful requests\t%d\nTelemetry successful requests\t%d\nConfirmed\t%d\nMissing (at least)\t%d\n",
		v.CheckedFrom.Format(time.RFC3339), v.CheckedUntil.Format(time.RFC3339), v.LedgerRequests, v.TelemetryRequests, v.ConfirmedRequests, v.MissingRequests)
	switch v.Status {
	case "gaps_detected":
		_, _ = fmt.Fprintf(tw, "Note\ttelemetry saw requests the billing ledger lacks; investigate before finalizing\n")
	case "partial":
		_, _ = fmt.Fprintf(tw, "Note\ttelemetry is sampled, so it confirms only part of the billed usage; no gaps found\n")
	case "unverifiable":
		_, _ = fmt.Fprintf(tw, "Note\trequest telemetry holds no evidence for this period (disabled, sampled out, or expired)\n")
	}
}
