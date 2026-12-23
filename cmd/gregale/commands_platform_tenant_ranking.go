package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const platformTenantRankingUsage = "usage: gregale api tenant ranking list [--sort impact|cost|margin|revenue|requests|health|upgrade] [--month YYYY-MM] [--limit N]"

var rankingSorts = []string{api.Customer360SortImpact, api.Customer360SortCost, api.Customer360SortMargin,
	api.Customer360SortRevenue, api.Customer360SortRequests, api.Customer360SortHealth, api.Customer360SortUpgrade}

// cmdPlatformTenantRanking ranks the account's customers for one month
// (ADR-20261209093623).
func cmdPlatformTenantRanking(args []string) int {
	fs := newFlagSet("platform-tenants ranking", flag.ContinueOnError)
	sort := fs.String("sort", api.Customer360SortImpact, "impact, cost, margin (lowest first), revenue, requests, health (lowest score first) or upgrade (customers refused most by their plan)")
	month := fs.String("month", "", "UTC month (default: this month)")
	limit := fs.Int("limit", api.Customer360ListDefault, fmt.Sprintf("customers to show (1..%d)", api.Customer360ListMax))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	_, monthErr := time.Parse("2006-01", *month)
	if fs.NArg() != 0 || !slices.Contains(rankingSorts, *sort) || *limit < 1 || *limit > api.Customer360ListMax ||
		(*month != "" && monthErr != nil) {
		PrintUsage(osStderr, platformTenantRankingUsage, "platform-tenants")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListCustomer360(context.Background(), *month, *sort, *limit)
	if err != nil {
		return printErr("Customer ranking failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printCustomerRanking(out)
	return 0
}

func printCustomerRanking(out api.Customer360ListResponse) {
	_, _ = fmt.Fprintf(osStdout, "Customers by %s, %s – %s (cost is an estimate)\n\n", out.Sort,
		out.PeriodStart.Format(time.DateOnly), out.PeriodEnd.Format(time.RFC3339))
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	health := slices.ContainsFunc(out.Customers, func(c api.Customer360ListEntry) bool { return c.Health != nil })
	header := "CUSTOMER\tREF\tOPEN ISSUES\tREQUESTS\tERRORS\tAI TOKENS\tREVENUE\tEST. COST\tMARGIN"
	if health {
		header += "\tHEALTH"
	}
	refused := slices.ContainsFunc(out.Customers, func(c api.Customer360ListEntry) bool { return c.UpgradeSignal != nil })
	if refused {
		header += "\tREFUSED (7D)"
	}
	_, _ = fmt.Fprintln(tw, header)
	for _, c := range out.Customers {
		margin := "-"
		if c.MarginMillicents != nil {
			margin = formatMillicents(c.CostCurrency, *c.MarginMillicents)
		}
		score := ""
		if health {
			score = "\t-"
			if c.Health != nil {
				score = fmt.Sprintf("\t%d %s", c.Health.Score, c.Health.Band)
			}
		}
		if refused {
			score += "\t" + upgradeCell(c.UpgradeSignal)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d\t%d\t%d\t%s\t%s\t%s%s\n", c.Customer.Name, c.Customer.ExternalRef, c.OpenIssues, c.Issues,
			c.Requests, c.Errors, c.AITokens, formatMillicents(c.RevenueCurrency, c.RevenueMillicents),
			formatMillicents(c.CostCurrency, c.CostMillicents), margin, score)
	}
	_ = tw.Flush()
	if out.Truncated {
		_, _ = fmt.Fprintf(osStdout, "\nOnly the first %d customers were ranked.\n", api.Customer360MaxListed)
	}
	if len(out.Unavailable) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nUnavailable: %v\n", out.Unavailable)
	}
}

// upgradeCell is a customer's refusals, marked when they are an upgrade
// signal (ADR-20261223120000).
func upgradeCell(u *api.CustomerUpgradeSummary) string {
	switch {
	case u == nil:
		return "-"
	case u.Signal:
		return fmt.Sprintf("%d wants more", u.Refusals)
	}
	return fmt.Sprintf("%d", u.Refusals)
}

// formatBasisPoints prints a rate in basis points as a percentage.
func formatBasisPoints(bp int64) string {
	return fmt.Sprintf("%d.%02d%%", bp/100, bp%100)
}
