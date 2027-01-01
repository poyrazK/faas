package main

// `gregale agent purchase` (dispatched as `agents purchases`;
// ADR-20261231203032 §9): what hosted agents buy from outside sellers with the
// customer's own wallet. It is the internal agent-purchases capability, so the
// commands stay hidden until it is released to the account.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
)

const agentPurchasesUsage = "usage: gregale agent purchase <list|get|wallet list|wallet create|wallet pause|wallet resume|wallet delete|policy list|policy set|policy clear> [args]"

type agentPurchaseVerb struct {
	args           int
	need, optional []string
	usage          string
	run            func(context.Context, *Client, *agentPurchaseFlags) (any, error)
}

var agentPurchaseVerbs = map[string]agentPurchaseVerb{
	"list": {optional: []string{"run", "agent", "tenant", "state", "limit", "before"}, usage: "list [--run ID] [--agent NAME] [--tenant UUID] [--state STATE] [--limit N] [--before PURCHASE_ID]",
		run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
			return c.ListAgentPurchases(ctx, api.AgentPurchaseFilter{Run: f.runID, Agent: f.agent, Tenant: f.tenant, State: f.state, Before: f.before, Limit: f.limit})
		}},
	"get": {args: 1, usage: "get <purchase-id>", run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
		return c.GetAgentPurchase(ctx, f.arg)
	}},
	"wallets": {usage: "wallet list", run: func(ctx context.Context, c *Client, _ *agentPurchaseFlags) (any, error) {
		return c.ListPaymentConnections(ctx)
	}},
	"wallet-create": {need: []string{"provider"}, optional: []string{"tenant"}, usage: "wallet create --provider fake [--tenant UUID]",
		run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
			return c.CreatePaymentConnection(ctx, api.CreatePaymentConnectionRequest{Provider: f.provider, Tenant: f.tenant})
		}},
	"wallet-pause": {args: 1, usage: "wallet pause <wallet-id>", run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
		return c.PausePaymentConnection(ctx, f.arg)
	}},
	"wallet-resume": {args: 1, usage: "wallet resume <wallet-id>", run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
		return c.ResumePaymentConnection(ctx, f.arg)
	}},
	"wallet-delete": {args: 1, usage: "wallet delete <wallet-id>", run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
		return agentOfferDone{OK: true, Message: "Wallet removed. Its purchases stay listed."}, c.DeletePaymentConnection(ctx, f.arg)
	}},
	"policies": {usage: "policy list", run: func(ctx context.Context, c *Client, _ *agentPurchaseFlags) (any, error) {
		return c.ListPurchasePolicies(ctx)
	}},
	"policy-set": {need: []string{"max-price"}, optional: []string{"max-per-day", "max-per-month", "ask-above", "seller", "trust-listed-sellers", "agent", "tenant", "expires-in-days"},
		usage: "policy set --max-price USD [--max-per-day USD] [--max-per-month USD] [--seller HOST]... [--ask-above USD] [--trust-listed-sellers] [--agent NAME] [--tenant UUID] [--expires-in-days N]",
		run:   agentPurchasePolicySet},
	"policy-clear": {args: 1, usage: "policy clear <policy-id>", run: func(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
		return agentOfferDone{OK: true, Message: "Purchase policy cleared. What it counted stays."}, c.ClearPurchasePolicy(ctx, f.arg)
	}},
}

type agentPurchaseFlags struct {
	arg                                       string
	runID, agent, tenant, state, before       string
	limit, expiresInDays                      int
	provider                                  string
	maxPrice, maxPerDay, maxPerMonth, askOver string
	sellers                                   repeatedFlag
	trust                                     bool
	set                                       map[string]bool
}

func (f *agentPurchaseFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.runID, "run", "", "only this run's purchases")
	fs.StringVar(&f.agent, "agent", "", "agent name or ID")
	fs.StringVar(&f.tenant, "tenant", "", "platform tenant UUID")
	fs.StringVar(&f.state, "state", "", "only purchases in this state")
	fs.StringVar(&f.before, "before", "", "continue after this purchase ID")
	fs.IntVar(&f.limit, "limit", 0, "purchases per page")
	fs.StringVar(&f.provider, "provider", "", "fake: a wallet without money, on a test network")
	fs.StringVar(&f.maxPrice, "max-price", "", "highest price of one purchase in USD")
	fs.StringVar(&f.maxPerDay, "max-per-day", "", "USD per UTC day")
	fs.StringVar(&f.maxPerMonth, "max-per-month", "", "USD per UTC month")
	fs.StringVar(&f.askOver, "ask-above", "", "highest price in USD that needs no person, at a listed seller")
	fs.Var(&f.sellers, "seller", "host agents may buy from, such as api.example.com or *.example.com; repeatable")
	fs.BoolVar(&f.trust, "trust-listed-sellers", false, "keep --ask-above in force after a run has read outside content")
	fs.IntVar(&f.expiresInDays, "expires-in-days", 0, "days until the policy stops allowing anything")
}

func cmdAgentPurchases(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentPurchasesUsage, "agents")
		return 1
	}
	verb, ok := agentPurchaseVerbs[args[0]]
	if !ok {
		return printUnknownSubcommand(os.Stderr, "agents purchases", nestedCliCommand("agents", "purchases"), args[0])
	}
	fs := newFlagSet("agents purchases "+args[0], flag.ContinueOnError)
	f := agentPurchaseFlags{set: map[string]bool{}}
	f.register(fs)
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	rules := agentOfferVerb{args: verb.args, need: verb.need, optional: verb.optional}
	if !rules.accepts(fs, f.set) {
		PrintUsage(os.Stderr, "usage: gregale agent purchase "+verb.usage, "agents")
		return 1
	}
	f.arg = fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := verb.run(context.Background(), client, &f)
	if err != nil {
		return printErr("Agent purchase command failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	return jsonOut(printAgentPurchases(osStdout, out))
}

func agentPurchasePolicySet(ctx context.Context, c *Client, f *agentPurchaseFlags) (any, error) {
	req := api.SetPurchasePolicyRequest{Agent: f.agent, Tenant: f.tenant, PurchasePolicyRules: api.PurchasePolicyRules{Sellers: slices.Clone(f.sellers), TrustListedSellers: f.trust}}
	if req.Sellers == nil {
		req.Sellers = []string{}
	}
	for _, amount := range []struct {
		name, text string
		to         *int64
	}{{"max-price", f.maxPrice, &req.MaxPerPurchaseMicroUSD}, {"max-per-day", f.maxPerDay, &req.MaxPerDayMicroUSD},
		{"max-per-month", f.maxPerMonth, &req.MaxPerMonthMicroUSD}, {"ask-above", f.askOver, &req.AskAboveMicroUSD}} {
		if !f.set[amount.name] {
			continue
		}
		n, err := purchase.ParseUSD(amount.text)
		if err != nil {
			return nil, fmt.Errorf("--%s is an amount in USD such as 0.05", amount.name)
		}
		*amount.to = n
	}
	if f.agent == "" && f.tenant == "" && (req.MaxPerDayMicroUSD == 0 || req.MaxPerMonthMicroUSD == 0) {
		return nil, errors.New("the organization's policy needs --max-per-day and --max-per-month")
	}
	if f.set["expires-in-days"] {
		req.ExpiresInDays = &f.expiresInDays
	}
	return c.SetPurchasePolicy(ctx, req)
}

func printAgentPurchases(w io.Writer, out any) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	switch v := out.(type) {
	case api.AgentPurchaseList:
		if len(v.Items) == 0 {
			_, err := fmt.Fprintln(w, "No purchases.")
			return err
		}
		_, _ = fmt.Fprintln(tw, "ID\tCREATED\tSTATE\tPRICE\tSELLER\tRUN\tPURPOSE")
		for _, p := range v.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(p.ID), p.CreatedAt.UTC().Format(time.RFC3339), purchaseState(p), purchasePrice(p),
				terminalSafe(p.Seller), terminalSafe(p.RunID), terminalSafe(terminalSafeLine(orDash(p.Purpose), 60)))
		}
		if v.NextBefore != "" {
			_, _ = fmt.Fprintf(tw, "More: --before %s\n", terminalSafe(v.NextBefore))
		}
	case api.AgentPurchase:
		for _, row := range [][2]string{{"ID", v.ID}, {"State", purchaseState(v)}, {"Price", purchasePrice(v)}, {"Seller", v.Seller}, {"Request", v.Method + " " + v.URL},
			{"Purpose", v.Purpose}, {"Asked or refused because", strings.ReplaceAll(v.Reason, "_", " ")}, {"Approval", v.ApprovalID}, {"Run", v.RunID},
			{"Tenant", v.Tenant}, {"Wallet", v.ConnectionID}, {"Paid to", v.Recipient}, {"Transaction", v.Transaction}, {"Created", v.CreatedAt.UTC().Format(time.RFC3339)}} {
			if row[1] != "" {
				_, _ = fmt.Fprintf(tw, "%s\t%s\n", row[0], terminalSafe(terminalSafeLine(row[1], 500)))
			}
		}
	case api.PaymentConnectionList:
		if len(v.Items) == 0 {
			_, err := fmt.Fprintln(w, "No wallets. Create a test one: gregale agent purchase wallet create --provider fake")
			return err
		}
		printWallets(tw, v.Items)
	case api.PaymentConnection:
		printWallets(tw, []api.PaymentConnection{v})
	case api.PurchasePolicyList:
		if len(v.Items) == 0 {
			_, err := fmt.Fprintln(w, "No purchase policy, so agents can buy nothing.")
			return err
		}
		printPurchasePolicies(tw, v.Items)
	case api.PurchasePolicy:
		printPurchasePolicies(tw, []api.PurchasePolicy{v})
	case agentOfferDone:
		_, _ = fmt.Fprintln(tw, v.Message)
	}
	return tw.Flush()
}

// purchaseState adds what the state alone hides: a payment nobody delivered
// for, and one that the seller may still have taken.
func purchaseState(p api.AgentPurchase) string {
	switch {
	case p.Delivered != nil && !*p.Delivered:
		return "paid, not delivered"
	case p.State == string(purchase.Unknown):
		return "unknown, counted as spent"
	}
	return terminalSafe(strings.ReplaceAll(p.State, "_", " "))
}

func purchasePrice(p api.AgentPurchase) string {
	price := purchase.FormatUSD(p.PriceMicroUSD)
	if !p.Livemode {
		price += " (test)"
	}
	return price
}

func printWallets(w io.Writer, items []api.PaymentConnection) {
	_, _ = fmt.Fprintln(w, "ID\tPROVIDER\tSTATE\tMONEY\tADDRESS\tTENANT")
	for _, c := range items {
		money := "test"
		if c.Livemode {
			money = "real"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(c.ID), terminalSafe(c.Provider), terminalSafe(c.State), money, terminalSafe(c.WalletAddress), terminalSafe(orDash(c.Tenant)))
	}
}

func printPurchasePolicies(w io.Writer, items []api.PurchasePolicy) {
	_, _ = fmt.Fprintln(w, "ID\tFOR\tMAX PRICE\tDAY\tMONTH\tASK ABOVE\tSELLERS\tEXPIRES")
	for _, p := range items {
		whose := []string{}
		if p.Agent != "" {
			whose = append(whose, "agent "+p.Agent)
		}
		if p.Tenant != "" {
			whose = append(whose, "tenant "+p.Tenant)
		}
		if len(whose) == 0 {
			whose = append(whose, "organization")
		}
		total := func(used, limit int64) string {
			if limit == 0 {
				return "-"
			}
			return purchase.FormatUSD(used) + " of " + purchase.FormatUSD(limit)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(p.ID), terminalSafe(strings.Join(whose, ", ")), purchase.FormatUSD(p.MaxPerPurchaseMicroUSD),
			total(p.Used.DayMicroUSD, p.MaxPerDayMicroUSD), total(p.Used.MonthMicroUSD, p.MaxPerMonthMicroUSD), purchase.FormatUSD(p.AskAboveMicroUSD),
			terminalSafe(orDash(strings.Join(p.Sellers, ","))), p.ExpiresAt.UTC().Format(time.DateOnly))
	}
}
