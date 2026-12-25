package main

// `gregale agent offer` (dispatched as `agents offers`; ADR-20261222164500):
// sell a hosted agent to the account's platform tenants. It is the internal
// agent-offers capability, so the commands stay hidden until it is released
// to the account.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentOffersUsage = "usage: gregale agent offer <list|get|set|delete|plan list|plan set|plan delete|limits get|limits set|link create|link revoke|charge list|charge waive|key list|key delete> [args]"
	// agentOfferNone clears an optional limit.
	agentOfferNone = "none"
	// agentOfferSchemaMaxBytes stops a wrong file before it is sent; the API
	// has its own, smaller limit.
	agentOfferSchemaMaxBytes = 1 << 20
)

// agentOfferVerb is one command: how many arguments it takes, the flags it
// must have and those it may have.
type agentOfferVerb struct {
	args           int
	need, optional []string
	usage          string
	run            func(context.Context, *Client, *agentOfferFlags) (any, error)
}

var agentOfferVerbs = map[string]agentOfferVerb{
	"list": {run: agentOfferList, usage: "list"},
	"get":  {args: 1, run: agentOfferGet, usage: "get <agent>"},
	"set": {args: 1, run: agentOfferSet, optional: []string{"title", "description", "agent-version", "price", "compute-price", "ai-markup-basis-points", "failed-runs", "model-key", "input-schema", "customer-start"},
		usage: "set <agent> [--title TEXT] [--description TEXT] [--agent-version N|latest] [--price USD | --compute-price USD --ai-markup-basis-points N --failed-runs charge|free] [--model-key seller|customer] [--input-schema FILE] [--customer-start[=false]]"},
	"delete":       {args: 1, run: agentOfferDelete, usage: "delete <agent>"},
	"plans":        {need: []string{"plan"}, run: agentOfferPlans, usage: "plan list --plan NAME"},
	"plan-set":     {args: 1, need: []string{"plan"}, optional: []string{"included-runs", "max-runs-per-day", "max-concurrent"}, run: agentOfferPlanSet, usage: "plan set <agent> --plan NAME [--included-runs N] [--max-runs-per-day N|none] [--max-concurrent N|none]"},
	"plan-delete":  {args: 1, need: []string{"plan"}, run: agentOfferPlanDelete, usage: "plan delete <agent> --plan NAME"},
	"limits":       {optional: []string{"tenant"}, run: agentOfferLimits, usage: "limits get [--tenant UUID]"},
	"limits-set":   {optional: []string{"tenant", "monthly-spend", "starts"}, run: agentOfferLimitsSet, usage: "limits set [--tenant UUID] [--monthly-spend USD|none] [--starts on|paused]"},
	"link-create":  {need: []string{"tenant"}, optional: []string{"allow", "seller-name"}, run: agentOfferLinkCreate, usage: "link create --tenant UUID [--allow run,approve,keys] [--seller-name NAME]"},
	"link-revoke":  {need: []string{"tenant"}, run: agentOfferLinkRevoke, usage: "link revoke --tenant UUID"},
	"charges":      {need: []string{"tenant"}, optional: []string{"month", "before", "limit"}, run: agentOfferCharges, usage: "charge list --tenant UUID [--month YYYY-MM] [--limit N] [--before RUN_ID]"},
	"charge-waive": {args: 1, need: []string{"tenant", "reason"}, run: agentOfferChargeWaive, usage: "charge waive <run-id> --tenant UUID --reason TEXT"},
	"keys":         {need: []string{"tenant"}, run: agentOfferKeys, usage: "key list --tenant UUID"},
	"key-delete":   {args: 1, need: []string{"tenant"}, run: agentOfferKeyDelete, usage: "key delete <provider> --tenant UUID"},
}

type agentOfferFlags struct {
	arg                                              string
	title, description, version, price, computePrice string
	failedRuns, modelKey, schema                     string
	aiMarkup                                         int64
	customerStart                                    bool
	plan, maxPerDay, maxConcurrent                   string
	includedRuns                                     int64
	tenant, monthlySpend, starts, allow, sellerName  string
	month, before, reason                            string
	limit                                            int
	set                                              map[string]bool
}

func (f *agentOfferFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.title, "title", "", "what the customer sees the agent called")
	fs.StringVar(&f.description, "description", "", "what the customer reads about it")
	fs.StringVar(&f.version, "agent-version", "", "agent version to sell, or latest")
	fs.StringVar(&f.price, "price", "", "USD for each run that succeeds")
	fs.StringVar(&f.computePrice, "compute-price", "", "USD per GB-hour of a run's memory")
	fs.Int64Var(&f.aiMarkup, "ai-markup-basis-points", 0, "markup on what a run's model calls cost you; 10000 = 100%")
	fs.StringVar(&f.failedRuns, "failed-runs", "", "usage pricing: charge or free")
	fs.StringVar(&f.modelKey, "model-key", "", "whose provider key runs use: seller or customer")
	fs.StringVar(&f.schema, "input-schema", "", "JSON Schema file of the inputs a customer sends")
	fs.BoolVar(&f.customerStart, "customer-start", false, "let customers whose plan lists the agent start runs")
	fs.StringVar(&f.plan, "plan", "", "tenant plan name")
	fs.Int64Var(&f.includedRuns, "included-runs", 0, "runs the plan includes per UTC month")
	fs.StringVar(&f.maxPerDay, "max-runs-per-day", "", "runs one customer may start per UTC day, or none")
	fs.StringVar(&f.maxConcurrent, "max-concurrent", "", "runs one customer may have open at once, or none")
	fs.StringVar(&f.tenant, "tenant", "", "platform tenant UUID")
	fs.StringVar(&f.monthlySpend, "monthly-spend", "", "USD per UTC month for the runs a customer starts, or none to inherit")
	fs.StringVar(&f.starts, "starts", "", "on or paused")
	fs.StringVar(&f.allow, "allow", "", "what the page may do besides read: run, approve, keys")
	fs.StringVar(&f.sellerName, "seller-name", "", "your name as the page shows it")
	fs.StringVar(&f.month, "month", "", "UTC month (YYYY-MM)")
	fs.StringVar(&f.before, "before", "", "continue after this run ID")
	fs.IntVar(&f.limit, "limit", 0, "charges per page")
	fs.StringVar(&f.reason, "reason", "", "why the charge is waived")
}

func cmdAgentOffers(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentOffersUsage, "agents")
		return 1
	}
	verb, ok := agentOfferVerbs[args[0]]
	if !ok {
		return printUnknownSubcommand(os.Stderr, "agents offers", nestedCliCommand("agents", "offers"), args[0])
	}
	fs := newFlagSet("agents offers "+args[0], flag.ContinueOnError)
	f := agentOfferFlags{set: map[string]bool{}}
	f.register(fs)
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	if !verb.accepts(fs, f.set) {
		PrintUsage(os.Stderr, "usage: gregale agent offer "+verb.usage, "agents")
		return 1
	}
	f.arg = fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := verb.run(context.Background(), client, &f)
	if err != nil {
		return printErr("Agent offer command failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	return jsonOut(printAgentOffers(osStdout, out))
}

func (v agentOfferVerb) accepts(fs *flag.FlagSet, set map[string]bool) bool {
	if fs.NArg() != v.args || (v.args == 1 && fs.Arg(0) == "") || !flagsWithin(fs, slices.Concat(v.need, v.optional)) {
		return false
	}
	for _, name := range v.need {
		if !set[name] || strings.TrimSpace(fs.Lookup(name).Value.String()) == "" {
			return false
		}
	}
	return true
}

// agentOfferDone is the answer of a command whose API call returns nothing.
type agentOfferDone struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func agentOfferList(ctx context.Context, c *Client, _ *agentOfferFlags) (any, error) {
	return c.ListAgentOffers(ctx)
}

func agentOfferGet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.GetAgentOffer(ctx, f.arg)
}

// agentOfferSet writes a new revision: the current offer with the flags
// given, or a new offer when the agent has none.
func agentOfferSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	req := api.AgentOfferRequest{}
	current, err := c.GetAgentOffer(ctx, f.arg)
	var problem *api.APIError
	switch {
	case err == nil:
		req = api.AgentOfferRequest{Title: current.Title, Description: current.Description, Version: current.Version, Pricing: current.Pricing,
			ModelKey: current.ModelKey, InputSchema: current.InputSchema, CustomerStart: current.CustomerStart}
	case errors.As(err, &problem) && problem.Problem.Code == api.CodeAgentOfferNotFound:
	default:
		return nil, err
	}
	if req, err = applyAgentOfferFlags(req, f); err != nil {
		return nil, err
	}
	return c.PutAgentOffer(ctx, f.arg, req)
}

func applyAgentOfferFlags(req api.AgentOfferRequest, f *agentOfferFlags) (api.AgentOfferRequest, error) {
	if f.set["title"] {
		req.Title = strings.TrimSpace(f.title)
	}
	if req.Title == "" {
		return req, errors.New("--title is required: it is what your customers see")
	}
	if f.set["description"] {
		req.Description = f.description
	}
	if f.set["agent-version"] {
		version, err := agentOfferCount("agent-version", f.version, "latest")
		if err != nil {
			return req, err
		}
		req.Version = version
	}
	if f.set["model-key"] {
		req.ModelKey = f.modelKey
	}
	if f.set["customer-start"] {
		req.CustomerStart = f.customerStart
	}
	if f.set["input-schema"] {
		schema, err := readAgentOfferSchema(f.schema)
		if err != nil {
			return req, err
		}
		req.InputSchema = schema
	}
	pricing, err := agentOfferPricingFlags(req.Pricing, req.ModelKey, f)
	req.Pricing = pricing
	return req, err
}

// agentOfferPricingFlags changes the pricing. Naming a price of the other
// model switches to it; the terms of the old one do not carry over.
func agentOfferPricingFlags(p api.AgentOfferPricing, modelKey string, f *agentOfferFlags) (api.AgentOfferPricing, error) {
	usage := f.set["compute-price"] || f.set["ai-markup-basis-points"] || f.set["failed-runs"]
	switch {
	case f.set["price"] && usage:
		return p, errors.New("--price is a fixed price per successful run; --compute-price, --ai-markup-basis-points and --failed-runs price by usage. Use one or the other")
	case f.set["price"]:
		price, err := parseUSDMillicents(f.price)
		if err != nil {
			return p, fmt.Errorf("--price: %w", err)
		}
		return api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}, nil
	case usage && p.Model != api.AgentPricingUsage:
		p = api.AgentOfferPricing{Model: api.AgentPricingUsage}
	case p.Model == "":
		return p, errors.New("set a price: --price for each successful run, or --compute-price, --ai-markup-basis-points and --failed-runs for usage")
	}
	if p.Model != api.AgentPricingUsage {
		return p, nil
	}
	if f.set["compute-price"] {
		price, err := parseUSDMillicents(f.computePrice)
		if err != nil {
			return p, fmt.Errorf("--compute-price: %w", err)
		}
		p.ComputeMillicentsPerGBHour = &price
	}
	if f.set["failed-runs"] {
		if f.failedRuns != "charge" && f.failedRuns != "free" {
			return p, errors.New("--failed-runs is charge or free")
		}
		charge := f.failedRuns == "charge"
		p.ChargeFailedRuns = &charge
	}
	if modelKey == api.AgentModelKeyCustomer {
		if f.set["ai-markup-basis-points"] {
			return p, errors.New("--ai-markup-basis-points does not apply with --model-key customer: the customer pays its provider itself")
		}
		p.AIMarkupBasisPoints = nil
	} else if f.set["ai-markup-basis-points"] {
		p.AIMarkupBasisPoints = &f.aiMarkup
	}
	var missing []string
	if p.ComputeMillicentsPerGBHour == nil {
		missing = append(missing, "--compute-price")
	}
	if p.AIMarkupBasisPoints == nil && modelKey != api.AgentModelKeyCustomer {
		missing = append(missing, "--ai-markup-basis-points")
	}
	if p.ChargeFailedRuns == nil {
		missing = append(missing, "--failed-runs")
	}
	if len(missing) > 0 {
		return p, fmt.Errorf("usage pricing also needs %s", strings.Join(missing, " and "))
	}
	return p, nil
}

func readAgentOfferSchema(path string) (json.RawMessage, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, fmt.Errorf("--input-schema: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, agentOfferSchemaMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("--input-schema: %w", err)
	}
	if len(raw) > agentOfferSchemaMaxBytes || !json.Valid(raw) {
		return nil, fmt.Errorf("--input-schema: %s is not a JSON Schema file", path)
	}
	return raw, nil
}

// agentOfferCount reads a positive number, or the word that stands for unset.
func agentOfferCount(name, value, unset string) (*int, error) {
	if value == unset {
		return nil, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return nil, fmt.Errorf("--%s takes a number from 1, or %s", name, unset)
	}
	return &n, nil
}

func agentOfferDelete(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Offer withdrawn. Runs already started keep their price."}, c.WithdrawAgentOffer(ctx, f.arg)
}

func agentOfferPlans(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	plan, err := findTenantPlan(ctx, c, f.plan)
	if err != nil {
		return nil, err
	}
	return c.ListPlanAgents(ctx, plan.ID)
}

// agentOfferPlanSet changes the terms given and keeps the plan's others.
func agentOfferPlanSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	plan, err := findTenantPlan(ctx, c, f.plan)
	if err != nil {
		return nil, err
	}
	listed, err := c.ListPlanAgents(ctx, plan.ID)
	if err != nil {
		return nil, err
	}
	req := api.PlanAgentRequest{}
	for _, a := range listed.Items {
		if a.Agent == f.arg {
			req = api.PlanAgentRequest{IncludedRunsPerMonth: a.IncludedRunsPerMonth, MaxRunsPerDay: a.MaxRunsPerDay, MaxConcurrent: a.MaxConcurrent}
		}
	}
	if f.set["included-runs"] {
		req.IncludedRunsPerMonth = f.includedRuns
	}
	if f.set["max-runs-per-day"] {
		if req.MaxRunsPerDay, err = agentOfferCount("max-runs-per-day", f.maxPerDay, agentOfferNone); err != nil {
			return nil, err
		}
	}
	if f.set["max-concurrent"] {
		if req.MaxConcurrent, err = agentOfferCount("max-concurrent", f.maxConcurrent, agentOfferNone); err != nil {
			return nil, err
		}
	}
	saved, err := c.PutPlanAgent(ctx, plan.ID, f.arg, req)
	if err != nil {
		return nil, err
	}
	for _, a := range saved.Items {
		if a.Agent == f.arg {
			return a, nil
		}
	}
	return nil, fmt.Errorf("the terms were saved, but the plan no longer lists %s", f.arg)
}

func agentOfferPlanDelete(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	plan, err := findTenantPlan(ctx, c, f.plan)
	if err != nil {
		return nil, err
	}
	return agentOfferDone{OK: true, Message: "The plan no longer lists the agent."}, c.DeletePlanAgent(ctx, plan.ID, f.arg)
}

func agentOfferLimits(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	if f.set["tenant"] && f.tenant == "" {
		return nil, errors.New("--tenant is empty; leave it out for the account's limits")
	}
	return c.GetAgentCustomerSettings(ctx, f.tenant)
}

func agentOfferLimitsSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	// An empty variable in a script must not change every customer's limits.
	if f.set["tenant"] && f.tenant == "" {
		return nil, errors.New("--tenant is empty; leave it out to change the account's limits")
	}
	if !f.set["monthly-spend"] && !f.set["starts"] {
		return nil, errors.New("give --monthly-spend, --starts or both")
	}
	current, err := c.GetAgentCustomerSettings(ctx, f.tenant)
	if err != nil {
		return nil, err
	}
	req := api.AgentCustomerSettingsRequest{StartsPaused: current.StartsPaused, MonthlySpendMillicents: current.MonthlySpendMillicents}
	if f.set["starts"] {
		if f.starts != "on" && f.starts != "paused" {
			return nil, errors.New("--starts is on or paused")
		}
		req.StartsPaused = f.starts == "paused"
	}
	if f.set["monthly-spend"] {
		req.MonthlySpendMillicents = nil
		if f.monthlySpend != agentOfferNone {
			spend, err := parseUSDMillicents(f.monthlySpend)
			if err != nil {
				return nil, fmt.Errorf("--monthly-spend: %w", err)
			}
			req.MonthlySpendMillicents = &spend
		}
	}
	return c.PutAgentCustomerSettings(ctx, f.tenant, req)
}

var agentOfferLinkScopes = map[string]string{"read": api.ScopePlatformTenantAgentsRead, "run": api.ScopePlatformTenantAgentsRun,
	"approve": api.ScopePlatformTenantAgentsApprove, "keys": api.ScopePlatformTenantAgentKeysManage}

func agentOfferLinkCreate(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	req := api.AgentPageLinkRequest{SellerName: f.sellerName}
	for _, name := range strings.Split(f.allow, ",") {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		scope, ok := agentOfferLinkScopes[name]
		if !ok {
			return nil, fmt.Errorf("--allow takes run, approve and keys, not %q", name)
		}
		req.Scopes = append(req.Scopes, scope)
	}
	return c.MintAgentsPageLink(ctx, f.tenant, req)
}

func agentOfferLinkRevoke(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Every link and open page of the customer ended."}, c.EndAgentsPageSessions(ctx, f.tenant)
}

func agentOfferCharges(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentRunCharges(ctx, f.tenant, f.month, f.before, f.limit)
}

func agentOfferChargeWaive(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.WaiveAgentRunCharge(ctx, f.tenant, f.arg, f.reason)
}

func agentOfferKeys(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListTenantAgentModelKeys(ctx, f.tenant)
}

func agentOfferKeyDelete(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Key deleted. The customer's runs on it stop at their next model call."}, c.DeleteTenantAgentModelKey(ctx, f.tenant, f.arg)
}

func printAgentOffers(w io.Writer, out any) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	switch v := out.(type) {
	case agentOfferDone:
		_, _ = fmt.Fprintln(tw, v.Message)
	case api.AgentOfferList:
		_, _ = fmt.Fprintln(tw, "AGENT\tTITLE\tPRICE\tAT MOST PER RUN\tMODEL KEY\tCUSTOMERS START\tREVISION")
		for _, o := range v.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n", o.Agent, terminalSafe(terminalSafeLine(o.Title, 40)), formatAgentOfferPrice(o.Pricing),
				formatOptionalUSD(o.MaxRunMillicents), o.ModelKey, yesNo(o.CustomerStart), o.Revision)
		}
	case api.AgentOffer:
		printAgentOffer(tw, v)
	case api.PlanAgentList:
		_, _ = fmt.Fprintln(tw, "AGENT\tINCLUDED RUNS/MONTH\tMAX STARTS/DAY\tMAX OPEN")
		for _, a := range v.Items {
			printPlanAgent(tw, a)
		}
	case api.PlanAgent:
		_, _ = fmt.Fprintln(tw, "AGENT\tINCLUDED RUNS/MONTH\tMAX STARTS/DAY\tMAX OPEN")
		printPlanAgent(tw, v)
	case api.AgentCustomerSettings:
		starts := "on"
		if v.Effective.StartsPaused {
			starts = "paused"
		}
		from := ""
		if v.MonthlySpendMillicents == nil {
			from = " (inherited)"
		}
		_, _ = fmt.Fprintf(tw, "Customer starts\t%s\nSpend limit per customer per month\t%s%s\n", starts,
			formatMillicents(api.BillingCurrency, v.Effective.MonthlySpendMillicents), from)
	case api.AgentPageLink:
		_, _ = fmt.Fprintf(tw, "Link\t%s\nOpens once, until\t%s\nAllows\t%s\n", v.URL, v.ExpiresAt.UTC().Format(time.RFC3339), strings.Join(v.Scopes, ", "))
	case api.AgentRunChargeList:
		printAgentRunCharges(tw, v.Currency, v.Items)
		if v.NextBefore != "" {
			_, _ = fmt.Fprintf(tw, "\nMore: --before %s\n", v.NextBefore)
		}
	case api.AgentRunCharge:
		printAgentRunCharges(tw, api.BillingCurrency, []api.AgentRunCharge{v})
	case api.AgentModelKeyList:
		_, _ = fmt.Fprintln(tw, "PROVIDER\tSTORED\tCHANGED")
		for _, k := range v.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", k.Provider, k.CreatedAt.UTC().Format(time.RFC3339), k.UpdatedAt.UTC().Format(time.RFC3339))
		}
	}
	return tw.Flush()
}

func printAgentOffer(tw io.Writer, o api.AgentOffer) {
	version := "latest"
	if o.Version != nil {
		version = strconv.Itoa(*o.Version)
	}
	_, _ = fmt.Fprintf(tw, "Agent\t%s (version %s)\nTitle\t%s\nPrice\t%s\nAt most per run\t%s\nModel key\t%s\nCustomers start runs\t%s\nRevision\t%d\n", o.Agent, version,
		terminalSafe(terminalSafeLine(o.Title, 200)), formatAgentOfferPrice(o.Pricing), formatOptionalUSD(o.MaxRunMillicents), o.ModelKey, yesNo(o.CustomerStart), o.Revision)
	for _, warning := range o.Warnings {
		_, _ = fmt.Fprintf(tw, "Warning\t%s\n", terminalSafe(warning.Message))
	}
}

func printPlanAgent(tw io.Writer, a api.PlanAgent) {
	limit := func(n *int) string {
		if n == nil {
			return "-"
		}
		return strconv.Itoa(*n)
	}
	_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", a.Agent, a.IncludedRunsPerMonth, limit(a.MaxRunsPerDay), limit(a.MaxConcurrent))
}

func printAgentRunCharges(tw io.Writer, currency string, items []api.AgentRunCharge) {
	_, _ = fmt.Fprintln(tw, "RUN\tAGENT\tFINISHED\tAMOUNT\tREASON\tBILLED\tWAIVED")
	for _, c := range items {
		waived := "-"
		if c.Waiver != nil {
			waived = terminalSafe(terminalSafeLine(c.Waiver.Reason, 40))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.RunID, c.Agent, c.FinishedAt.UTC().Format(time.RFC3339),
			formatMillicents(currency, c.AmountMillicents), c.Reason, yesNo(c.StatementID != ""), waived)
	}
}

func formatOptionalUSD(v *int64) string {
	if v == nil {
		return "-"
	}
	return formatMillicents(api.BillingCurrency, *v)
}

func formatAgentOfferPrice(p api.AgentOfferPricing) string {
	if p.Model != api.AgentPricingUsage {
		return formatOptionalUSD(p.PriceMillicents) + " per successful run"
	}
	out := formatOptionalUSD(p.ComputeMillicentsPerGBHour) + " per GB-hour"
	if p.AIMarkupBasisPoints != nil {
		out += fmt.Sprintf(", models + %d bps", *p.AIMarkupBasisPoints)
	}
	if p.ChargeFailedRuns != nil && *p.ChargeFailedRuns {
		return out + ", failed runs charged"
	}
	return out + ", failed runs free"
}
