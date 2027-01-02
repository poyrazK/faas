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
	agentOffersUsage = "usage: gregale agent offer <list|get|set|delete|plan list|plan set|plan delete|limits get|limits set|link create|link revoke|charge list|charge waive|dispute list|dispute accept|dispute reject|key list|key delete|page get|page set|earning list|earning get|signup list|signup approve|signup hold|schedule list|schedule delete> [args]"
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
	"set": {args: 1, run: agentOfferSet, optional: []string{"title", "description", "agent-version", "price", "compute-price", "ai-markup-basis-points", "failed-runs", "failed-checks", "model-key", "input-schema", "customer-start", "trial-runs", "files", "chat", "chat-pricing", "chat-messages-max", "connect"},
		usage: "set <agent> [--title TEXT] [--description TEXT] [--agent-version N|latest] [--price USD | --compute-price USD --ai-markup-basis-points N --failed-runs charge|free] [--failed-checks charge|free] [--model-key seller|customer] [--input-schema FILE] [--customer-start[=false]] [--trial-runs N] [--files none|optional|required] [--chat[=false]] [--chat-pricing message|conversation] [--chat-messages-max N] [--connect PROVIDER:SCOPE,SCOPE|none]..."},
	"delete":         {args: 1, run: agentOfferDelete, usage: "delete <agent>"},
	"plans":          {need: []string{"plan"}, run: agentOfferPlans, usage: "plan list --plan NAME"},
	"plan-set":       {args: 1, need: []string{"plan"}, optional: []string{"included-runs", "max-runs-per-day", "max-concurrent"}, run: agentOfferPlanSet, usage: "plan set <agent> --plan NAME [--included-runs N] [--max-runs-per-day N|none] [--max-concurrent N|none]"},
	"plan-delete":    {args: 1, need: []string{"plan"}, run: agentOfferPlanDelete, usage: "plan delete <agent> --plan NAME"},
	"limits":         {optional: []string{"tenant"}, run: agentOfferLimits, usage: "limits get [--tenant UUID]"},
	"limits-set":     {optional: []string{"tenant", "monthly-spend", "starts"}, run: agentOfferLimitsSet, usage: "limits set [--tenant UUID] [--monthly-spend USD|none] [--starts on|paused]"},
	"link-create":    {need: []string{"tenant"}, optional: []string{"allow", "seller-name"}, run: agentOfferLinkCreate, usage: "link create --tenant UUID [--allow run,approve,keys,connect] [--seller-name NAME]"},
	"link-revoke":    {need: []string{"tenant"}, run: agentOfferLinkRevoke, usage: "link revoke --tenant UUID"},
	"charges":        {need: []string{"tenant"}, optional: []string{"month", "before", "limit"}, run: agentOfferCharges, usage: "charge list --tenant UUID [--month YYYY-MM] [--limit N] [--before RUN_ID]"},
	"charge-waive":   {args: 1, need: []string{"tenant", "reason"}, run: agentOfferChargeWaive, usage: "charge waive <run-id> --tenant UUID --reason TEXT"},
	"disputes":       {optional: []string{"state", "before", "limit"}, run: agentOfferDisputes, usage: "dispute list [--state open|accepted|rejected] [--limit N] [--before RUN_ID]"},
	"dispute-accept": {args: 1, need: []string{"tenant"}, optional: []string{"reply"}, run: agentOfferDisputeAccept, usage: "dispute accept <run-id> --tenant UUID [--reply TEXT]"},
	"dispute-reject": {args: 1, need: []string{"tenant", "reply"}, run: agentOfferDisputeReject, usage: "dispute reject <run-id> --tenant UUID --reply TEXT"},
	"keys":           {need: []string{"tenant"}, run: agentOfferKeys, usage: "key list --tenant UUID"},
	"key-delete":     {args: 1, need: []string{"tenant"}, run: agentOfferKeyDelete, usage: "key delete <provider> --tenant UUID"},
	"page":           {run: agentOfferPage, usage: "page get"},
	"page-set": {optional: []string{"seller-name", "home-url", "accent-color", "domain", "logo", "public-name", "signup-plan", "signups-per-day", "auth-app", "show-ratings"}, run: agentOfferPageSet,
		usage: "page set [--seller-name NAME] [--home-url URL] [--accent-color #RRGGBB] [--domain HOST] [--logo FILE] [--public-name NAME --signup-plan PLAN] [--signups-per-day N] [--auth-app NAME] [--show-ratings[=false]] (none clears a field; --public-name none stops sign-ups)"},
	// ADR-20261231165000.
	"widget": {run: agentOfferWidget, usage: "widget get"},
	"widget-set": {optional: []string{"site", "visitor-messages", "visitor-messages-per-day"}, run: agentOfferWidgetSet,
		usage: "widget set [--site ORIGIN]... [--visitor-messages N] [--visitor-messages-per-day N] (--site replaces the list)"},
	"widget-delete": {run: agentOfferWidgetDelete, usage: "widget delete"},
	"ratings":       {args: 1, run: agentOfferRatings, usage: "rating list <agent>"},
	// ADR-20270102120000.
	"earnings":        {optional: []string{"month"}, run: agentOfferEarnings, usage: "earning list [--month YYYY-MM]"},
	"earnings-get":    {args: 1, optional: []string{"month"}, run: agentOfferEarningsGet, usage: "earning get <agent> [--month YYYY-MM]"},
	"signups":         {optional: []string{"standing"}, run: agentOfferSignups, usage: "signup list [--standing trial|card|approved|held]"},
	"signup-approve":  {args: 1, run: agentOfferSignupApprove, usage: "signup approve <tenant-id>"},
	"signup-hold":     {args: 1, run: agentOfferSignupHold, usage: "signup hold <tenant-id>"},
	"schedules":       {need: []string{"tenant"}, run: agentOfferSchedules, usage: "schedule list --tenant UUID"},
	"schedule-delete": {args: 1, need: []string{"tenant"}, run: agentOfferScheduleDelete, usage: "schedule delete <schedule-id> --tenant UUID"},
}

type agentOfferFlags struct {
	arg                                              string
	title, description, version, price, computePrice string
	failedRuns, failedChecks, modelKey, schema       string
	aiMarkup                                         int64
	customerStart, showRatings                       bool
	plan, maxPerDay, maxConcurrent                   string
	includedRuns                                     int64
	tenant, monthlySpend, starts, allow, sellerName  string
	month, before, reason, reply, disputeState       string
	limit                                            int
	trialRuns                                        int
	files                                            string
	chat                                             bool
	chatPricing                                      string
	chatMessagesMax                                  int
	connect                                          connectFlag
	homeURL, accentColor, domain, logo               string
	publicName, signupPlan, standing, authApp        string
	signupsPerDay                                    int
	sites                                            siteFlag
	visitorMessages, visitorMessagesPerDay           int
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
	fs.StringVar(&f.failedChecks, "failed-checks", "", "charge or free: a run whose outcome checks failed; charge takes what it used, at most --price")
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
	fs.StringVar(&f.allow, "allow", "", "what the page may do besides read: run, approve, keys, connect")
	fs.StringVar(&f.sellerName, "seller-name", "", "your name as the page shows it")
	fs.StringVar(&f.month, "month", "", "UTC month (YYYY-MM)")
	fs.StringVar(&f.before, "before", "", "continue after this run ID")
	fs.IntVar(&f.limit, "limit", 0, "charges per page")
	fs.IntVar(&f.trialRuns, "trial-runs", 0, "runs each customer gets free, once")
	fs.StringVar(&f.files, "files", "", "whether customers send files with a run: none, optional or required")
	fs.BoolVar(&f.chat, "chat", false, "let customers hold conversations; each message is one run")
	fs.StringVar(&f.chatPricing, "chat-pricing", "", "what --price buys in a conversation: message (each answer) or conversation (all of it, once)")
	fs.IntVar(&f.chatMessagesMax, "chat-messages-max", 0, "messages a customer may send in a conversation that is charged once")
	fs.Var(&f.connect, "connect", "account a customer connects first, as provider:scope,scope; repeatable, or none")
	fs.StringVar(&f.homeURL, "home-url", "", "your page where customers open their agents, or none")
	fs.StringVar(&f.accentColor, "accent-color", "", "color of the page's buttons (#rrggbb), or none")
	fs.StringVar(&f.domain, "domain", "", "verified custom domain that serves only the page, or none")
	fs.StringVar(&f.logo, "logo", "", "PNG or JPEG file, or none")
	fs.StringVar(&f.publicName, "public-name", "", "name of the public page where strangers sign up, or none to stop sign-ups")
	fs.StringVar(&f.signupPlan, "signup-plan", "", "tenant plan new customers start on; the page lists its agents")
	fs.BoolVar(&f.showRatings, "show-ratings", false, "show on the public page how many charged customers were happy with each agent")
	fs.Var(&f.sites, "site", "origin that may show the widget, such as https://www.example.com; repeatable")
	fs.IntVar(&f.visitorMessages, "visitor-messages", 0, "messages a visitor may send before signing in: 0 to 3")
	fs.IntVar(&f.visitorMessagesPerDay, "visitor-messages-per-day", 0, "messages all such visitors may send in one UTC day")
	fs.IntVar(&f.signupsPerDay, "signups-per-day", 0, "new customers the page takes in one UTC day")
	fs.StringVar(&f.authApp, "auth-app", "", "Gregale Auth app people may sign in with too, or none")
	fs.StringVar(&f.standing, "standing", "", "only customers in this state: trial, card, approved or held")
	fs.StringVar(&f.reason, "reason", "", "why the charge is waived")
	fs.StringVar(&f.reply, "reply", "", "what the customer reads as your answer")
	fs.StringVar(&f.disputeState, "state", "", "open, accepted or rejected")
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
			ModelKey: current.ModelKey, InputSchema: current.InputSchema, CustomerStart: current.CustomerStart,
			TrialRuns: current.TrialRuns, Connections: current.Connections, Files: current.Files, Chat: current.Chat,
			ChatPricing: current.ChatPricing, ChatMessagesMax: current.ChatMessagesMax}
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
	if f.set["trial-runs"] {
		req.TrialRuns = f.trialRuns
	}
	if f.set["files"] {
		req.Files = f.files
	}
	if f.set["chat"] {
		req.Chat = f.chat
	}
	if f.set["chat-pricing"] {
		req.ChatPricing = f.chatPricing
	}
	if f.set["chat-messages-max"] {
		req.ChatMessagesMax = f.chatMessagesMax
	} else if req.ChatPricing != api.AgentChatPerConversation {
		req.ChatMessagesMax = 0
	}
	if f.set["connect"] {
		req.Connections = f.connect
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
	if f.set["failed-checks"] {
		if f.failedChecks != "charge" && f.failedChecks != "free" {
			return p, errors.New("--failed-checks is charge or free")
		}
		charge := f.failedChecks == "charge"
		p.ChargeFailedChecks = &charge
	}
	usage := f.set["compute-price"] || f.set["ai-markup-basis-points"] || f.set["failed-runs"]
	perRun := f.set["price"] || p.Model == api.AgentPricingPerRun
	chargeChecks := p.ChargeFailedChecks != nil && *p.ChargeFailedChecks && (f.set["failed-checks"] || p.Model == api.AgentPricingPerRun)
	switch {
	case perRun && !f.set["failed-runs"] && (chargeChecks || !usage):
		return agentOfferPerRunFlags(p, modelKey, f)
	case f.set["price"]:
		return p, errors.New("--price is a fixed price per successful run; --compute-price and --ai-markup-basis-points go with it only with --failed-checks charge, and --failed-runs does not")
	case usage && p.Model != api.AgentPricingUsage:
		old := p
		p = api.AgentOfferPricing{Model: api.AgentPricingUsage}
		if f.set["failed-checks"] {
			p.ChargeFailedChecks = old.ChargeFailedChecks
		}
	case p.Model == "":
		return p, errors.New("set a price: --price for each successful run, or --compute-price, --ai-markup-basis-points and --failed-runs for usage")
	}
	if f.set["failed-runs"] {
		if f.failedRuns != "charge" && f.failedRuns != "free" {
			return p, errors.New("--failed-runs is charge or free")
		}
		charge := f.failedRuns == "charge"
		p.ChargeFailedRuns = &charge
	}
	p, missing, err := agentOfferUsageFlags(p, modelKey, f)
	if err != nil {
		return p, err
	}
	if p.ChargeFailedRuns == nil {
		missing = append(missing, "--failed-runs")
	}
	if len(missing) > 0 {
		return p, fmt.Errorf("usage pricing also needs %s", strings.Join(missing, " and "))
	}
	return p, nil
}

// agentOfferPerRunFlags changes a price per successful run, and the prices of
// what a run used that apply when its outcome checks fail.
func agentOfferPerRunFlags(p api.AgentOfferPricing, modelKey string, f *agentOfferFlags) (api.AgentOfferPricing, error) {
	out := api.AgentOfferPricing{Model: api.AgentPricingPerRun}
	if p.Model == api.AgentPricingPerRun {
		out = p
	}
	if f.set["price"] {
		price, err := parseUSDMillicents(f.price)
		if err != nil {
			return p, fmt.Errorf("--price: %w", err)
		}
		out.PriceMillicents = &price
	}
	if f.set["failed-checks"] {
		out.ChargeFailedChecks = p.ChargeFailedChecks
	}
	if out.ChargeFailedChecks == nil || !*out.ChargeFailedChecks {
		return api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: out.PriceMillicents}, nil
	}
	out, missing, err := agentOfferUsageFlags(out, modelKey, f)
	if err != nil {
		return p, err
	}
	if len(missing) > 0 {
		return p, fmt.Errorf("--failed-checks charge also needs %s: they price what such a run used", strings.Join(missing, " and "))
	}
	return out, nil
}

// agentOfferUsageFlags changes the prices of what a run uses and names the
// flags that are still missing.
func agentOfferUsageFlags(p api.AgentOfferPricing, modelKey string, f *agentOfferFlags) (api.AgentOfferPricing, []string, error) {
	if f.set["compute-price"] {
		price, err := parseUSDMillicents(f.computePrice)
		if err != nil {
			return p, nil, fmt.Errorf("--compute-price: %w", err)
		}
		p.ComputeMillicentsPerGBHour = &price
	}
	if modelKey == api.AgentModelKeyCustomer {
		if f.set["ai-markup-basis-points"] {
			return p, nil, errors.New("--ai-markup-basis-points does not apply with --model-key customer: the customer pays its provider itself")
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
	return p, missing, nil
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
	"approve": api.ScopePlatformTenantAgentsApprove, "keys": api.ScopePlatformTenantAgentKeysManage, "connect": api.ScopePlatformTenantAgentsConnect}

func agentOfferLinkCreate(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	req := api.AgentPageLinkRequest{SellerName: f.sellerName}
	for _, name := range strings.Split(f.allow, ",") {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		scope, ok := agentOfferLinkScopes[name]
		if !ok {
			return nil, fmt.Errorf("--allow takes run, approve, keys and connect, not %q", name)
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

func agentOfferDisputes(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentChargeDisputes(ctx, f.disputeState, f.before, f.limit)
}

func agentOfferDisputeAccept(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.DecideAgentChargeDispute(ctx, f.tenant, f.arg, true, f.reply)
}

func agentOfferDisputeReject(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.DecideAgentChargeDispute(ctx, f.tenant, f.arg, false, f.reply)
}

func agentOfferKeys(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListTenantAgentModelKeys(ctx, f.tenant)
}

func agentOfferKeyDelete(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Key deleted. The customer's runs on it stop at their next model call."}, c.DeleteTenantAgentModelKey(ctx, f.tenant, f.arg)
}

// connectFlag collects --connect values; none empties the list.
type connectFlag []api.AgentOfferConnection

func (c *connectFlag) String() string {
	parts := make([]string, 0, len(*c))
	for _, one := range *c {
		parts = append(parts, one.Provider+":"+strings.Join(one.Scopes, ","))
	}
	return strings.Join(parts, " ")
}

func (c *connectFlag) Set(value string) error {
	if value == agentOfferNone {
		*c = nil
		return nil
	}
	// A scope can hold a colon, a provider cannot.
	provider, scopes, ok := strings.Cut(value, ":")
	if !ok || provider == "" || scopes == "" {
		return errors.New("write it as provider:scope,scope, such as github:repo, or none")
	}
	*c = append(*c, api.AgentOfferConnection{Provider: provider, Scopes: strings.Split(scopes, ",")})
	return nil
}

func agentOfferPage(ctx context.Context, c *Client, _ *agentOfferFlags) (any, error) {
	return c.GetAgentSellerPage(ctx)
}

// agentOfferPageSet changes the fields given and keeps the others.
func agentOfferPageSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	if len(f.set) == 0 {
		return nil, errors.New("give at least one of --seller-name, --home-url, --accent-color, --domain, --logo, --public-name, --signup-plan, --signups-per-day, --auth-app and --show-ratings")
	}
	var logo []byte
	if f.set["logo"] && f.logo != agentOfferNone {
		image, err := readAgentPageLogo(f.logo)
		if err != nil {
			return nil, err
		}
		logo = image
	}
	page, err := c.GetAgentSellerPage(ctx)
	if err != nil {
		return nil, err
	}
	req := api.AgentSellerPageRequest{SellerName: page.SellerName, HomeURL: page.HomeURL, AccentColor: page.AccentColor, Domain: page.Domain, Public: page.Public}
	changed, err := agentOfferPublicPage(ctx, c, f, &req)
	if err != nil {
		return nil, err
	}
	for name, field := range map[string]struct{ from, to *string }{"seller-name": {&f.sellerName, &req.SellerName}, "home-url": {&f.homeURL, &req.HomeURL},
		"accent-color": {&f.accentColor, &req.AccentColor}, "domain": {&f.domain, &req.Domain}} {
		if !f.set[name] {
			continue
		}
		if changed, *field.to = true, strings.TrimSpace(*field.from); *field.to == agentOfferNone {
			*field.to = ""
		}
	}
	if changed {
		if page, err = c.PutAgentSellerPage(ctx, req); err != nil {
			return nil, err
		}
	}
	if !f.set["logo"] {
		return page, nil
	}
	if page.HasLogo = len(logo) > 0; page.HasLogo {
		return page, c.PutAgentSellerPageLogo(ctx, logo)
	}
	return page, c.DeleteAgentSellerPageLogo(ctx)
}

// agentOfferPublicPage changes the public part of the page the flags name.
func agentOfferPublicPage(ctx context.Context, c *Client, f *agentOfferFlags, req *api.AgentSellerPageRequest) (bool, error) {
	if !f.set["public-name"] && !f.set["signup-plan"] && !f.set["signups-per-day"] && !f.set["auth-app"] && !f.set["show-ratings"] {
		return false, nil
	}
	if f.publicName == agentOfferNone {
		if f.set["signup-plan"] || f.set["signups-per-day"] || f.set["auth-app"] || f.set["show-ratings"] {
			return false, errors.New("--public-name none stops sign-ups, so it takes no --signup-plan, --signups-per-day, --auth-app or --show-ratings")
		}
		req.Public = nil
		return true, nil
	}
	public := api.AgentPublicPageSettings{}
	if req.Public != nil {
		public = *req.Public
	}
	if f.set["public-name"] {
		public.Slug = strings.TrimSpace(f.publicName)
	}
	if f.set["show-ratings"] {
		public.ShowRatings = f.showRatings
	}
	if f.set["signups-per-day"] {
		public.SignupsPerDay = f.signupsPerDay
	}
	if f.set["auth-app"] {
		if public.AuthApp = strings.TrimSpace(f.authApp); public.AuthApp == agentOfferNone {
			public.AuthApp = ""
		}
	}
	if f.set["signup-plan"] {
		plan, err := findTenantPlan(ctx, c, f.signupPlan)
		if err != nil {
			return false, err
		}
		public.SignupPlanID = plan.ID
	}
	if public.Slug == "" || public.SignupPlanID == "" {
		return false, errors.New("a public page needs --public-name and --signup-plan")
	}
	req.Public = &public
	return true, nil
}

// siteFlag collects --site values.
type siteFlag []string

func (s *siteFlag) String() string { return strings.Join(*s, " ") }

func (s *siteFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func agentOfferWidget(ctx context.Context, c *Client, _ *agentOfferFlags) (any, error) {
	return c.GetAgentWidget(ctx)
}

// agentOfferWidgetSet changes the fields given and keeps the others.
func agentOfferWidgetSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	if len(f.set) == 0 {
		return nil, errors.New("give at least one of --site, --visitor-messages and --visitor-messages-per-day")
	}
	widget, err := c.GetAgentWidget(ctx)
	var refused *api.APIError
	if errors.As(err, &refused) && refused.Problem.Code == api.CodeAgentWidgetNotFound {
		if !f.set["site"] {
			return nil, errors.New("you have no widget yet: name the sites that may show it with --site https://www.example.com")
		}
	} else if err != nil {
		return nil, err
	}
	req := api.AgentWidgetRequest{Sites: widget.Sites, VisitorMessages: widget.VisitorMessages, VisitorMessagesPerDay: widget.VisitorMessagesPerDay}
	if f.set["site"] {
		req.Sites = f.sites
	}
	if f.set["visitor-messages"] {
		req.VisitorMessages = f.visitorMessages
	}
	if f.set["visitor-messages-per-day"] {
		req.VisitorMessagesPerDay = f.visitorMessagesPerDay
	}
	return c.PutAgentWidget(ctx, req)
}

func agentOfferWidgetDelete(ctx context.Context, c *Client, _ *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "The widget is off on every site. Its key stays, so the script tags work again when you set sites."}, c.DeleteAgentWidget(ctx)
}

func printAgentWidget(tw io.Writer, v api.AgentWidget) {
	visitors := "must sign in first"
	if v.VisitorMessages > 0 {
		visitors = fmt.Sprintf("may send %d first, all together %d a day", v.VisitorMessages, v.VisitorMessagesPerDay)
	}
	_, _ = fmt.Fprintf(tw, "Sites\t%s\nVisitors\t%s\nScript tag\t%s\n", strings.Join(v.Sites, " "), visitors, v.Script)
	for _, warning := range v.Warnings {
		_, _ = fmt.Fprintf(tw, "Warning\t%s\n", terminalSafe(warning.Message))
	}
}

func agentOfferRatings(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentRatings(ctx, f.arg)
}

func agentOfferEarnings(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentEarnings(ctx, f.month)
}

func agentOfferEarningsGet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.GetAgentEarnings(ctx, f.arg, f.month)
}

func agentOfferSignups(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentSignups(ctx, f.standing)
}

func agentOfferSignupApprove(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Approved. The customer can start paid runs now."}, c.SetTenantAgentStanding(ctx, f.arg, api.AgentStandingApproved)
}

func agentOfferSignupHold(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "The customer can start only free runs now. Runs already started continue."},
		c.SetTenantAgentStanding(ctx, f.arg, api.AgentStandingHeld)
}

func readAgentPageLogo(path string) ([]byte, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, fmt.Errorf("--logo: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, api.AgentSellerPageLogoMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("--logo: %w", err)
	}
	if len(raw) == 0 || len(raw) > api.AgentSellerPageLogoMaxBytes {
		return nil, fmt.Errorf("--logo: %s must be a PNG or JPEG of at most %d KB", path, api.AgentSellerPageLogoMaxBytes>>10)
	}
	return raw, nil
}

func agentOfferSchedules(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListTenantAgentSchedules(ctx, f.tenant)
}

func agentOfferScheduleDelete(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return agentOfferDone{OK: true, Message: "Schedule deleted. Runs it already started continue."}, c.DeleteTenantAgentSchedule(ctx, f.tenant, f.arg)
}

func printAgentPage(tw io.Writer, p api.AgentSellerPage) {
	domain := "-"
	if p.Domain != "" {
		domain = p.Domain
		if !p.DomainActive {
			domain += " (not active: it is no longer a verified domain of your apps)"
		}
	}
	_, _ = fmt.Fprintf(tw, "Page\t%s\nSeller name\t%s\nYour page\t%s\nColor\t%s\nLogo\t%s\nDomain\t%s\n", p.URL, dashIfEmpty(terminalSafe(p.SellerName)),
		dashIfEmpty(p.HomeURL), dashIfEmpty(p.AccentColor), yesNo(p.HasLogo), domain)
	if p.Public != nil {
		_, _ = fmt.Fprintf(tw, "Public page\t%s\nSign-up plan\t%s\nNew customers a day\t%d\n", p.PublicURL, p.Public.SignupPlanID, p.Public.SignupsPerDay)
		if p.Public.AuthApp != "" {
			_, _ = fmt.Fprintf(tw, "Sign in with\temail, or Auth app %s (its --redirect-urls must allow the public page)\n", p.Public.AuthApp)
		}
	} else if p.PublicURL != "" {
		_, _ = fmt.Fprintf(tw, "Public page\t%s (takes no new customers)\n", p.PublicURL)
	}
	for _, warning := range p.Warnings {
		_, _ = fmt.Fprintf(tw, "Warning\t%s\n", terminalSafe(warning.Message))
	}
}

const agentEarningColumns = "RUNS\tSUCCEEDED\tCHARGED\tFREE\tEARNED\tMODELS\tMEMORY\tMARGIN\tWAIVED"

func agentEarningCells(currency string, s api.AgentEarningsSums) string {
	return fmt.Sprintf("%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\t%s", s.Runs, s.Succeeded, s.ChargedRuns, s.TrialRuns+s.IncludedRuns,
		formatMillicents(currency, s.RevenueMillicents), formatMillicents(currency, s.AICostMillicents), formatMillicents(currency, s.ComputeCostMillicents),
		formatMillicents(currency, s.MarginMillicents), formatMillicents(currency, s.WaivedMillicents))
}

func formatAgentRating(r *api.PublicAgentRating) string {
	if r == nil {
		return "-"
	}
	return fmt.Sprintf("%d%% of %d", r.PositivePercent, r.Customers)
}

func printAgentEarnings(tw io.Writer, v api.AgentEarningsList) {
	_, _ = fmt.Fprintf(tw, "AGENT\tCUSTOMERS\t%s\tHAPPY\n", agentEarningColumns)
	for _, a := range v.Items {
		name := a.Agent
		if a.Deleted {
			name += " (deleted)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", name, a.Customers, agentEarningCells(v.Currency, a.AgentEarningsSums), formatAgentRating(a.Rating))
	}
	_, _ = fmt.Fprintf(tw, "total\t\t%s\t\n", agentEarningCells(v.Currency, v.Total))
	printAgentEarningNotes(tw, v.Month, v.Total)
}

func printAgentEarningsReport(tw io.Writer, v api.AgentEarningsReport) {
	_, _ = fmt.Fprintf(tw, "CUSTOMER\tTENANT\t%s\n", agentEarningColumns)
	for _, c := range v.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", terminalSafe(terminalSafeLine(c.Customer, 40)), c.TenantID, agentEarningCells(v.Currency, c.AgentEarningsSums))
	}
	_, _ = fmt.Fprintf(tw, "total\t\t%s\n", agentEarningCells(v.Currency, v.AgentEarningsSums))
	printAgentEarningNotes(tw, v.Month, v.AgentEarningsSums)
	if n := int64(len(v.Items)); n < v.Customers {
		_, _ = fmt.Fprintf(tw, "Showing the %d customers with the lowest margin, of %d.\n", n, v.Customers)
	}
	if v.Rating != nil {
		_, _ = fmt.Fprintf(tw, "Happy customers, last year: %s\n", formatAgentRating(v.Rating))
	}
}

func printAgentEarningNotes(tw io.Writer, month string, sums api.AgentEarningsSums) {
	_, _ = fmt.Fprintf(tw, "\nRuns that finished in %s (UTC). Memory is an estimate. Plan prices are not in EARNED.\n", month)
	if sums.PendingRuns > 0 {
		_, _ = fmt.Fprintf(tw, "%d runs are not charged yet.\n", sums.PendingRuns)
	}
}

func printAgentSignups(tw io.Writer, items []api.AgentSignup) {
	_, _ = fmt.Fprintln(tw, "TENANT\tCUSTOMER\tSTANDING\tSTATUS\tSIGNED UP")
	for _, c := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.TenantID, terminalSafe(terminalSafeLine(c.Name, 60)), c.Standing, c.Status, c.CreatedAt.UTC().Format(time.RFC3339))
	}
}

func printAgentSchedules(tw io.Writer, items []api.CustomerAgentSchedule) {
	_, _ = fmt.Fprintln(tw, "SCHEDULE\tAGENT\tWHEN\tTIMEZONE\tSTATE\tNEXT\tLAST REFUSAL")
	for _, s := range items {
		state, next := s.State, "-"
		if s.PausedReason != "" {
			state += " (" + s.PausedReason + ")"
		}
		if s.NextRunAt != nil {
			next = s.NextRunAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, s.Agent, s.Schedule, s.Timezone, state, next, dashIfEmpty(s.LastRefusal))
	}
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
	case api.AgentChargeDisputeList:
		printAgentChargeDisputes(tw, v)
	case api.AgentRunCharge:
		printAgentRunCharges(tw, api.BillingCurrency, []api.AgentRunCharge{v})
	case api.AgentWidget:
		printAgentWidget(tw, v)
	case api.AgentEarningsList:
		printAgentEarnings(tw, v)
	case api.AgentEarningsReport:
		printAgentEarningsReport(tw, v)
	case api.AgentSellerPage:
		printAgentPage(tw, v)
	case api.AgentSignupList:
		printAgentSignups(tw, v.Items)
	case api.CustomerAgentScheduleList:
		printAgentSchedules(tw, v.Items)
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
	if o.TrialRuns > 0 {
		_, _ = fmt.Fprintf(tw, "Free runs per customer\t%d\n", o.TrialRuns)
	}
	if connect := connectFlag(o.Connections); len(connect) > 0 {
		_, _ = fmt.Fprintf(tw, "Customers connect\t%s\n", connect.String())
	}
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
	_, _ = fmt.Fprintln(tw, "RUN\tAGENT\tFINISHED\tAMOUNT\tREASON\tBILLED\tWAIVED\tDISPUTE")
	for _, c := range items {
		waived := "-"
		if c.Waiver != nil {
			waived = terminalSafe(terminalSafeLine(c.Waiver.Reason, 40))
		}
		dispute := "-"
		if c.Dispute != nil {
			dispute = c.Dispute.State
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.RunID, c.Agent, c.FinishedAt.UTC().Format(time.RFC3339),
			formatMillicents(currency, c.AmountMillicents), c.Reason, yesNo(c.StatementID != ""), waived, dispute)
	}
}

func printAgentChargeDisputes(tw io.Writer, list api.AgentChargeDisputeList) {
	_, _ = fmt.Fprintln(tw, "RUN\tTENANT\tCUSTOMER\tAGENT\tAMOUNT\tDISPUTED\tREASON\tREPLY")
	for _, d := range list.Items {
		reply := "-"
		if d.Reply != "" {
			reply = terminalSafe(terminalSafeLine(d.Reply, 60))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.RunID, d.TenantID, terminalSafe(terminalSafeLine(d.Customer, 40)), d.Agent,
			formatMillicents(list.Currency, d.AmountMillicents), d.DisputedAt.UTC().Format(time.RFC3339), terminalSafe(terminalSafeLine(d.Reason, 100)), reply)
	}
	if list.NextBefore != "" {
		_, _ = fmt.Fprintf(tw, "\nMore: --before %s\n", list.NextBefore)
	}
}

func formatOptionalUSD(v *int64) string {
	if v == nil {
		return "-"
	}
	return formatMillicents(api.BillingCurrency, *v)
}

func formatAgentOfferPrice(p api.AgentOfferPricing) string {
	usage := formatOptionalUSD(p.ComputeMillicentsPerGBHour) + " per GB-hour"
	if p.AIMarkupBasisPoints != nil {
		usage += fmt.Sprintf(", models + %d bps", *p.AIMarkupBasisPoints)
	}
	checks := p.ChargeFailedChecks
	if p.Model != api.AgentPricingUsage {
		out := formatOptionalUSD(p.PriceMillicents) + " per successful run"
		if checks != nil && *checks {
			out += "; failed checks " + usage
		}
		return out
	}
	chargedOrFree := map[bool]string{true: "charged", false: "free"}
	out := usage + ", failed runs " + chargedOrFree[p.ChargeFailedRuns != nil && *p.ChargeFailedRuns]
	if checks != nil {
		out += ", failed checks " + chargedOrFree[*checks]
	}
	return out
}
